import type { Department, Device, Gateway, HeadscaleClient, Organization } from '@/types/api';

export function grantFormOptions(scope: string, deviceId: string, device?: Pick<Device, 'webEnabled' | 'sshEnabled'>) {
  const isGlobalScope = scope === '@all' || scope === '@mesh';
  const isSubnetScope = scope.startsWith('@route/');
  const isBroad = isGlobalScope || isSubnetScope;
  // The device selector is hidden for subnets and may still hold "gateway".
  const isGateway = !isBroad && deviceId === 'gateway';
  const canExpire = !isGlobalScope && !isGateway;
  const serviceOptions: Array<{ value: string; label: string }> = [];
  if (isGateway) {
    serviceOptions.push(
      { value: 'ssh', label: 'SSH (22)' },
      { value: 'web', label: 'Web (80)' },
      { value: 'tcp', label: '其他 TCP' },
    );
  } else if (!isBroad && device) {
    if (device.webEnabled) serviceOptions.push({ value: 'web', label: 'Web' });
    if (device.sshEnabled) serviceOptions.push({ value: 'ssh', label: 'SSH' });
    serviceOptions.push({ value: 'tcp', label: '其他 TCP' }, { value: 'udp', label: '其他 UDP' });
  }
  return { isGlobalScope, isSubnetScope, isBroad, isGateway, canExpire, serviceOptions };
}

export function parseIPv4(value?: string | null): number | null {
  if (!value) return null;
  const parts = value.trim().split('.');
  if (parts.length !== 4) return null;
  let num = 0;
  for (const part of parts) {
    if (!/^(0|[1-9]\d*)$/.test(part)) return null;
    const n = Number(part);
    if (!Number.isInteger(n) || n < 0 || n > 255) return null;
    num = (num << 8) + n;
  }
  return num >>> 0;
}

// Match the private IPv4 ranges accepted by the gateway's 4via6 publisher.
export function isGatewaySubnet(value: string): boolean {
  const [address, mask] = value.trim().split('/');
  if (!/^[0-9.]+\/(0|[1-9]\d?)$/.test(value.trim())) return false;
  const ip = parseIPv4(address);
  const bits = Number(mask);
  if (ip === null || bits > 32) return false;
  return (bits >= 8 && ipMatchesCIDR(ip, '10.0.0.0/8')) ||
    (bits >= 12 && ipMatchesCIDR(ip, '172.16.0.0/12')) ||
    (bits >= 16 && ipMatchesCIDR(ip, '192.168.0.0/16'));
}

function ipMatchesCIDR(ipUint: number, cidr: string): boolean {
  const [addr, maskStr] = cidr.split('/');
  const netUint = parseIPv4(addr);
  const bits = Number(maskStr);
  if (netUint === null || !Number.isInteger(bits) || bits < 0 || bits > 32) return false;
  if (bits === 0) return true;
  const mask = (0xffffffff << (32 - bits)) >>> 0;
  return (ipUint & mask) === (netUint & mask);
}

export function format4via6(site: number, ipUint: number): string {
  const hi = (ipUint >>> 16).toString(16);
  const lo = (ipUint & 0xffff).toString(16);
  return `fd7a:115c:a1e0:b1a:0:${site.toString(16)}:${hi}:${lo}`;
}

export function resolveMeshDestination(
  gatewayId: string,
  host = '',
  port = 0,
  clients: HeadscaleClient[] = [],
  gateways: Gateway[] = [],
): string {
  const gw = gateways.find((g) => g.gatewayId === gatewayId);
  const cleanedHost = host.replace(/\/32$/, '').trim();
  const gwLan = gw?.lanIp?.split('/')[0]?.trim() || '';
  const isLocal = !cleanedHost || cleanedHost === gwLan;
  const ipUint = cleanedHost ? parseIPv4(cleanedHost) : null;
  const now = Date.now();

  for (const client of clients) {
    for (const dest of client.connections || []) {
      if (dest.gatewayId !== gatewayId) continue;
      if (dest.expiresAt && Date.parse(dest.expiresAt) <= now) continue;
      if (port > 0) {
        if (dest.udp) continue;
        if (dest.port && dest.port !== port) continue;
      }
      if (isLocal && dest.address) {
        return dest.address;
      }
      if (ipUint !== null && dest.site && dest.network && ipMatchesCIDR(ipUint, dest.network)) {
        return format4via6(dest.site, ipUint);
      }
    }
  }
  return '';
}

export function formatMeshWebURL(address: string, port: number, protocol: 'http' | 'https' = 'http'): string {
  const host = address.includes(':') ? `[${address}]` : address;
  return `${protocol}://${host}:${port}/`;
}

export function networkGatewayName(
  gateway: Partial<Gateway>,
  orgs: Organization[] = [],
  depts: Department[] = [],
): string {
  const dept = depts.find((d) => d.id === (gateway.canteenId || gateway.departmentId));
  const org = orgs.find((o) => o.id === (gateway.organizationId || gateway.schoolId || dept?.schoolId));
  const parts = [
    gateway.schoolName || org?.name,
    gateway.canteenName || dept?.name,
    gateway.name || gateway.hostname,
  ].filter((p): p is string => Boolean(p && p.trim()));
  return parts.length > 0 ? parts.join(' · ') : gateway.gatewayId || '网关';
}
