#!/usr/bin/python3
"""Restricted local maintenance AP controller. Never bridges or forwards traffic."""
import grp
import base64
import datetime
import http.server
import json
import os
from pathlib import Path
import re
import secrets
import signal
import socketserver
import subprocess
import threading
import time
import uuid

STATE = Path('/var/lib/screen-maintenance/state.json')
SOCKET = '/run/screen-maintenance/control.sock'
PROFILE = 'screen-maintenance'
HOTSPOT_PASSWORD = 'zyxkj1688'
ADDRESS = '192.168.50.1'
LOCK = threading.RLock()
DHCP = None
DHCP_INTERFACE = ''
ERROR = ''
STOPPED = threading.Event()
NETWORK_EVENT = threading.Event()
MONITOR_WATCHDOG = 60.0
QR_CACHE = {}
OFFLINE_SINCE = time.monotonic() - 30
WIFI_CONNECTING = False
WIFI_CONNECTED = False
WIFI_FAILURE = Path('/var/lib/screen-kiosk/wifi-failed')
AUTO = True
DEADLINE = threading.local()
NETWORK_HOLD_UNTIL = 0.0


def command(*args, timeout=20, data=None):
    remaining = getattr(DEADLINE, 'value', time.monotonic() + timeout) - time.monotonic()
    if remaining <= 0:
        raise RuntimeError('网络操作超时，请稍后查看状态')
    result = subprocess.run(args, input=data, text=True, capture_output=True,
                            timeout=min(timeout, remaining), env=dict(os.environ, LC_ALL='C'))
    if result.returncode:
        # Command arguments may contain a PSK. Never include them in errors.
        raise RuntimeError('网络操作失败，请检查网卡与服务状态')
    return result.stdout.strip()


def nm(*args):
    return command('/usr/bin/nmcli', '--wait', '15', *args)


def atomic_json(path, value, mode=0o600):
    temporary = path.with_suffix('.new')
    descriptor = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, mode)
    with os.fdopen(descriptor, 'w') as output:
        json.dump(value, output, ensure_ascii=True)
        output.write('\n')
        output.flush()
        os.fsync(output.fileno())
    os.chmod(temporary, mode)
    os.replace(temporary, path)


def load_state():
    if STATE.exists():
        value = json.loads(STATE.read_text())
        if value.get('password') != HOTSPOT_PASSWORD:
            value['password'] = HOTSPOT_PASSWORD
            atomic_json(STATE, value)
        return value
    suffix = secrets.token_hex(3)
    value = {'uuid': str(uuid.uuid4()), 'ssid': 'Screen-' + suffix,
             'password': HOTSPOT_PASSWORD, 'interface': ''}
    atomic_json(STATE, value)
    return value


def synchronize_ap_password(state):
    """Migrate an existing AP profile without changing its identity or SSID."""
    if state['uuid'] not in nm('-g', 'UUID', 'connection', 'show').splitlines():
        return
    current_password = nm('--show-secrets', '-g', '802-11-wireless-security.psk',
                          'connection', 'show', 'uuid', state['uuid'])
    if current_password == HOTSPOT_PASSWORD:
        return
    nm('connection', 'modify', 'uuid', state['uuid'], 'wifi-sec.psk', HOTSPOT_PASSWORD)
    current = active_interface(state)
    if current:
        nm('connection', 'up', 'uuid', state['uuid'], 'ifname', current)


def interfaces():
    output = nm('-t', '--escape', 'no', '-f', 'DEVICE,TYPE,STATE', 'device', 'status')
    devices = []
    for line in output.splitlines():
        parts = line.split(':', 2)
        if len(parts) != 3 or parts[1] != 'wifi':
            continue
        name, _, status = parts
        if not re.fullmatch(r'[a-zA-Z0-9_.-]{1,15}', name):
            continue
        ap = nm('-g', 'WIFI-PROPERTIES.AP', 'device', 'show', name).lower() == 'yes'
        devices.append({'name': name, 'ap': ap, 'state': status})
    return devices


def active_interface(state):
    for device in interfaces():
        current = nm('-g', 'GENERAL.CON-UUID', 'device', 'show', device['name'])
        if current == state['uuid']:
            return device['name']
    return ''


def status():
    state = load_state()
    devices = interfaces()
    active = active_interface(state)
    import ipaddress
    addresses = []
    for item in json.loads(command('/usr/sbin/ip', '-j', '-4', 'address')):
        if item.get('ifname') == 'lo':
            continue
        for entry in item.get('addr_info', []):
            address = ipaddress.ip_address(entry['local'])
            if address.is_private and not address.is_link_local:
                addresses.append('http://' + str(address) + '/')
    return {'supported': any(device['ap'] for device in devices), 'interfaces': devices,
            'active': bool(active), 'interface': active, 'ssid': state['ssid'],
            'address': 'http://' + ADDRESS + '/', 'addresses': addresses,
            'automatic': AUTO, 'error': ERROR}


def network_change_pending():
    global NETWORK_HOLD_UNTIL
    try:
        path = Path('/var/lib/screen-kiosk/network-pending.json')
        if path.stat().st_size > 4096:
            return False
        expiry = json.loads(path.read_text()).get('expiresAt', '')
        deadline = datetime.datetime.fromisoformat(expiry.replace('Z', '+00:00'))
        now = datetime.datetime.now(datetime.timezone.utc)
        if now < deadline < now + datetime.timedelta(minutes=5):
            # The API advertises a conservative deadline before its D-Bus call.
            # Leave the NM daemon extra time to finish rollback after marker cleanup.
            NETWORK_HOLD_UNTIL = max(NETWORK_HOLD_UNTIL, deadline.timestamp() + 15)
    except (OSError, ValueError, TypeError, AttributeError):
        pass
    return time.time() < NETWORK_HOLD_UNTIL


def isolated_rules(interface):
    if not re.fullmatch(r'[a-zA-Z0-9_.-]{1,15}', interface):
        raise ValueError('无效网卡')
    # An early drop remains effective even when other services enable forwarding.
    existing = subprocess.run(['/usr/sbin/nft', 'list', 'table', 'inet', 'screen_maintenance'],
                              capture_output=True, timeout=5).returncode == 0
    prefix = 'delete table inet screen_maintenance\n' if existing else ''
    # Replace the complete table in one netlink transaction, with no forwarding gap.
    rules = (prefix + 'table inet screen_maintenance {\n chain forward {\n'
             '  type filter hook forward priority -200; policy accept;\n'
             '  iifname "' + interface + '" drop;\n'
             '  oifname "' + interface + '" drop;\n }\n}\n')
    command('/usr/sbin/nft', '-f', '-', data=rules)


def remove_rules():
    subprocess.run(['/usr/sbin/nft', 'delete', 'table', 'inet', 'screen_maintenance'],
                   capture_output=True, timeout=5)


def stop_dhcp():
    global DHCP, DHCP_INTERFACE
    if DHCP is not None:
        DHCP.terminate()
        try:
            DHCP.wait(timeout=3)
        except subprocess.TimeoutExpired:
            DHCP.kill()
            DHCP.wait(timeout=3)
        DHCP = None
    DHCP_INTERFACE = ''


def ensure_dhcp(interface):
    global DHCP, DHCP_INTERFACE
    if DHCP is not None and DHCP.poll() is None and DHCP_INTERFACE == interface:
        return
    stop_dhcp()
    isolated_rules(interface)
    # Bind only the AP. No upstream DNS, gateway offer, NAT or business-LAN DHCP.
    DHCP = subprocess.Popen(['/usr/sbin/dnsmasq', '--keep-in-foreground',
        '--conf-file=/dev/null', '--port=0', '--bind-interfaces', '--interface=' + interface,
        '--listen-address=' + ADDRESS, '--dhcp-authoritative',
        '--dhcp-range=192.168.50.10,192.168.50.100,255.255.255.0,1h',
        '--dhcp-option=3', '--dhcp-option=6', '--dhcp-lease-max=32',
        '--dhcp-leasefile=/run/screen-maintenance/leases',
        '--pid-file=/run/screen-maintenance/dnsmasq.pid', '--user=root'],
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    time.sleep(0.15)
    if DHCP.poll() is not None:
        DHCP = None
        raise RuntimeError('维护热点 DHCP 服务未能启动')
    DHCP_INTERFACE = interface
    threading.Thread(target=watch_dhcp, args=(DHCP,), daemon=True).start()


def watch_dhcp(process):
    process.wait()
    if not STOPPED.is_set():
        NETWORK_EVENT.set()


def start_ap(interface=''):
    global AUTO
    state = load_state()
    devices = interfaces()
    current = active_interface(state)
    if current:
        if interface and current != interface:
            raise ValueError('请先关闭当前维护热点，再切换热点网卡')
        ensure_dhcp(current)
        AUTO = True
        return
    if not interface:
        interface = next((item['name'] for item in devices if item['ap'] and
                          not item['state'].startswith('connected')), '')
    if not any(item['name'] == interface and item['ap'] for item in devices):
        raise ValueError('没有可用的 AP 无线网卡；请使用有线局域网配置')
    # Reserve subnet only when it does not overlap an existing business interface.
    import ipaddress
    for item in json.loads(command('/usr/sbin/ip', '-j', '-4', 'address')):
        if item.get('ifname') == interface:
            continue
        for address in item.get('addr_info', []):
            if ipaddress.ip_network(address['local'] + '/' + str(address['prefixlen']),
                                    strict=False).overlaps(ipaddress.ip_network('192.168.50.0/24')):
                raise ValueError('维护网段与现有网络冲突，请使用有线局域网配置')
    isolated_rules(interface)
    try:
        existing = nm('-g', 'UUID', 'connection', 'show').splitlines()
        if state['uuid'] not in existing:
            nm('connection', 'add', 'type', 'wifi', 'ifname', interface,
               'con-name', PROFILE, 'connection.uuid', state['uuid'], 'ssid', state['ssid'],
               '802-11-wireless.mode', 'ap', '802-11-wireless.ap-isolation', '1',
               'wifi-sec.key-mgmt', 'wpa-psk', 'wifi-sec.psk', state['password'],
               'ipv4.method', 'manual', 'ipv4.addresses', ADDRESS + '/24',
               'ipv4.never-default', 'yes', 'ipv6.method', 'disabled',
               'connection.autoconnect', 'no')
        else:
            nm('connection', 'modify', 'uuid', state['uuid'], 'connection.interface-name', interface,
               'wifi-sec.psk', state['password'])
        nm('connection', 'up', 'uuid', state['uuid'], 'ifname', interface)
        ensure_dhcp(interface)
        state['interface'] = interface
        atomic_json(STATE, state)
        AUTO = True
    except Exception:
        try:
            nm('connection', 'down', 'uuid', state['uuid'])
        except Exception:
            pass
        stop_dhcp()
        try:
            if not active_interface(state):
                remove_rules()
        except Exception:
            pass  # Keep forward drops when we cannot establish AP shutdown.
        raise


def stop_ap(automatic=False):
    global AUTO
    if not automatic:
        AUTO = False  # Explicit stop suppresses automatic restart until next service boot.
    state = load_state()
    if active_interface(state):
        nm('connection', 'down', 'uuid', state['uuid'])
    stop_dhcp()
    remove_rules()


def qr_image(text):
    if text in QR_CACHE:
        return QR_CACHE[text]
    result = subprocess.run(['/usr/bin/qrencode', '-t', 'PNG', '-o', '-', '-s', '5', text],
                            capture_output=True, timeout=3)
    if result.returncode != 0 or not 0 < len(result.stdout) <= 65536:
        return ''
    image = 'data:image/png;base64,' + base64.b64encode(result.stdout).decode('ascii')
    if len(QR_CACHE) >= 8:
        QR_CACHE.clear()
    QR_CACHE[text] = image
    return image


def publish_access():
    value = status()
    if value['active']:
        value['password'] = load_state()['password']
        escape = lambda text: re.sub(r'([\\;,:\"])', r'\\\1', text)
        wifi = 'WIFI:T:WPA;S:' + escape(value['ssid']) + ';P:' + escape(value['password']) + ';;'
        value['qr'] = qr_image(wifi)
    address = value['address'] if value['active'] else next(iter(value.get('addresses', [])), '')
    if address:
        value['setupUrl'] = address.rstrip('/') + '/#page=network'
        value['setupQR'] = qr_image(value['setupUrl'])
    # The physical screen is the onboarding channel; never publish credentials in GET API.
    destination = Path('/var/lib/screen-kiosk/maintenance-access.js')
    data = 'window.screenMaintenanceAccess=' + json.dumps(value, ensure_ascii=True).replace('<', '\\u003c') + ';\n'
    temporary = destination.with_suffix('.new')
    temporary.write_text(data)
    os.chmod(temporary, 0o640)
    os.chown(temporary, 0, grp.getgrnam('screen').gr_gid)
    os.replace(temporary, destination)


def monitor_once():
    global OFFLINE_SINCE, WIFI_CONNECTING, WIFI_CONNECTED, NETWORK_HOLD_UNTIL
    state = load_state()
    active = active_interface(state)
    wifi_connected = False
    wifi_connecting = False
    for line in nm('-t', '--escape', 'no', '-f', 'DEVICE,TYPE,STATE', 'device', 'status').splitlines():
        fields = line.split(':', 2)
        if len(fields) != 3 or fields[1] != 'wifi' or fields[0] == active:
            continue
        wifi_connected |= fields[2].startswith('connected')
        wifi_connecting |= fields[2].startswith('connecting')
    if WIFI_CONNECTED and not wifi_connected:
        OFFLINE_SINCE = time.monotonic()
    WIFI_CONNECTED = wifi_connected
    failed = WIFI_CONNECTING and not wifi_connected and not wifi_connecting
    WIFI_CONNECTING = wifi_connecting
    try:
        failed |= 0 <= time.time() - float(WIFI_FAILURE.read_text()) < 120
        WIFI_FAILURE.unlink(missing_ok=True)
    except (OSError, ValueError):
        pass
    if failed and not wifi_connected:
        OFFLINE_SINCE = time.monotonic() - 30
        # The terminal API publishes failure only after successful NM rollback.
        # Do not retain the old checkpoint hold after that marker is removed.
        if not Path('/var/lib/screen-kiosk/network-pending.json').exists():
            NETWORK_HOLD_UNTIL = 0
    if wifi_connected or wifi_connecting:
        OFFLINE_SINCE = time.monotonic()
        if wifi_connected and active:
            stop_ap(automatic=True)
        elif active:
            ensure_dhcp(active)
        else:
            stop_dhcp()
            remove_rules()
        return
    if active:
        ensure_dhcp(active)
        return
    stop_dhcp()
    remove_rules()
    # Ethernet never changes AP policy. Only the Wi-Fi reconnect grace and
    # pending checkpoint expiry need timers; all other checks follow events.
    if not AUTO:
        return None
    if network_change_pending():
        return max(1.0, NETWORK_HOLD_UNTIL - time.time())
    remaining = 30 - (time.monotonic() - OFFLINE_SINCE)
    if remaining > 0:
        return remaining
    if any(device['ap'] and not device['state'].startswith('connected') for device in interfaces()):
        start_ap()
    return None


def network_signal_relevant(interface, signal_name, parameters):
    if interface == 'org.freedesktop.DBus.Properties' and signal_name == 'PropertiesChanged':
        changed_interface, changed, invalidated = parameters
        watched = {
            'org.freedesktop.NetworkManager': {'State', 'ActiveConnections', 'PrimaryConnection', 'WirelessEnabled'},
            'org.freedesktop.NetworkManager.Device': {'State', 'ActiveConnection', 'Ip4Config', 'Interface'},
            'org.freedesktop.NetworkManager.IP4Config': {'AddressData', 'Gateway', 'NameserverData'},
            'org.freedesktop.NetworkManager.Connection.Active': {'State'},
        }
        return bool((set(changed) | set(invalidated)) & watched.get(changed_interface, set()))
    return (interface, signal_name) in {
        ('org.freedesktop.NetworkManager', 'DeviceAdded'),
        ('org.freedesktop.NetworkManager', 'DeviceRemoved'),
        ('org.freedesktop.NetworkManager', 'StateChanged'),
        ('org.freedesktop.NetworkManager.Device', 'StateChanged'),
        ('org.freedesktop.NetworkManager.Connection.Active', 'StateChanged'),
        ('org.freedesktop.DBus', 'NameOwnerChanged'),
    }


def network_file_changed(path, other_path=None):
    watched = {'wifi-failed', 'network-pending.json'}
    if any(value and Path(value).name in watched for value in (path, other_path)):
        NETWORK_EVENT.set()


def listen_network_events():
    # python3-gi is already part of the local GTK settings runtime. Gio watches
    # system-bus signals and directory changes without spawning poll commands.
    from gi.repository import Gio, GLib
    while not STOPPED.is_set():
        connection = watcher = loop = None
        subscriptions = []
        try:
            connection = Gio.bus_get_sync(Gio.BusType.SYSTEM, None)
            loop = GLib.MainLoop()
            def signal_received(_connection, _sender, _path, interface, name, parameters, *_args):
                if network_signal_relevant(interface, name, parameters.unpack()):
                    NETWORK_EVENT.set()
            subscriptions.append(connection.signal_subscribe('org.freedesktop.NetworkManager', None, None, None, None, Gio.DBusSignalFlags.NONE, signal_received, None))
            subscriptions.append(connection.signal_subscribe('org.freedesktop.DBus', 'org.freedesktop.DBus', 'NameOwnerChanged', '/org/freedesktop/DBus', 'org.freedesktop.NetworkManager', Gio.DBusSignalFlags.NONE, signal_received, None))
            connection.connect('closed', lambda *_args: loop.quit())
            watcher = Gio.File.new_for_path('/var/lib/screen-kiosk').monitor_directory(Gio.FileMonitorFlags.WATCH_MOVES, None)
            watcher.connect('changed', lambda _watcher, file, other, _event: network_file_changed(file.get_path(), other.get_path() if other else None))
            NETWORK_EVENT.set()  # Also resync after the system bus reconnects.
            loop.run()
        except Exception:
            NETWORK_EVENT.set()  # The low-frequency watchdog still preserves recovery.
        finally:
            if watcher is not None:
                watcher.cancel()
            if connection is not None:
                for subscription in subscriptions:
                    connection.signal_unsubscribe(subscription)
        if STOPPED.wait(3):
            return


def monitor_delay(policy_delay):
    return MONITOR_WATCHDOG if policy_delay is None else min(MONITOR_WATCHDOG, max(0.0, policy_delay))


def monitor():
    global ERROR
    delay = 0.0
    while not STOPPED.is_set():
        NETWORK_EVENT.wait(delay)
        if STOPPED.wait(0.15):  # Coalesce a burst of related NetworkManager signals.
            return
        NETWORK_EVENT.clear()
        with LOCK:
            try:
                DEADLINE.value = time.monotonic() + 40
                delay = monitor_delay(monitor_once())
                ERROR = ''
                publish_access()
            except Exception as error:
                ERROR = str(error) if isinstance(error, (RuntimeError, ValueError)) else '维护热点暂不可用'
                delay = 10.0
                try:
                    publish_access()
                except Exception:
                    pass


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_GET(self):
        self.respond(False)

    def do_POST(self):
        self.respond(True)

    def respond(self, write):
        try:
            with LOCK:
                DEADLINE.value = time.monotonic() + 50
                if not write and self.path == '/status':
                    value = status()
                elif write and self.path in ('/start', '/stop', '/credentials'):
                    length = int(self.headers.get('Content-Length', '0'))
                    if not 0 <= length <= 1024:
                        raise ValueError('请求过长')
                    payload = json.loads(self.rfile.read(length) or b'{}')
                    if not isinstance(payload, dict) or set(payload) - {'interface'}:
                        raise ValueError('无效参数')
                    if self.path == '/start':
                        start_ap(payload.get('interface', ''))
                    elif self.path == '/stop':
                        stop_ap()
                    value = status()
                    if self.path == '/credentials':
                        value['password'] = load_state()['password']
                    publish_access()
                else:
                    self.send_error(404)
                    return
                body = json.dumps(value, ensure_ascii=True).encode()
                self.send_response(200)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Cache-Control', 'no-store')
                self.send_header('Content-Length', str(len(body)))
                self.end_headers()
                self.wfile.write(body)
        except Exception as error:
            message = str(error) if isinstance(error, (RuntimeError, ValueError)) else '维护热点操作失败'
            body = message.encode('utf-8')
            self.send_response(400)
            self.send_header('Content-Type', 'text/plain; charset=utf-8')
            self.send_header('Cache-Control', 'no-store')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)


class Server(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
    daemon_threads = True

    def get_request(self):
        connection, address = super().get_request()
        connection.settimeout(5)
        return connection, address


def main():
    STATE.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    os.chmod(STATE.parent, 0o700)
    synchronize_ap_password(load_state())
    try:
        os.unlink(SOCKET)
    except FileNotFoundError:
        pass
    with Server(SOCKET, Handler) as server:
        os.chown(SOCKET, 0, grp.getgrnam('screen').gr_gid)
        os.chmod(SOCKET, 0o660)
        threading.Thread(target=listen_network_events, daemon=True).start()
        threading.Thread(target=monitor, daemon=True).start()
        def shutdown(*_args):
            STOPPED.set()
            NETWORK_EVENT.set()
            threading.Thread(target=server.shutdown, daemon=True).start()
        signal.signal(signal.SIGTERM, shutdown)
        signal.signal(signal.SIGINT, shutdown)
        try:
            server.serve_forever(poll_interval=0.5)
        finally:
            stop_dhcp()
            # Keep forward drops if the AP is still active on service failure.
            try:
                if not active_interface(load_state()):
                    remove_rules()
            except Exception:
                pass


if __name__ == '__main__':
    main()
