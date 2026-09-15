#!/usr/bin/env python3
"""Real-browser coverage for independent fixed-device service switches."""
from __future__ import annotations
import json, os, threading, unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlparse
from playwright.sync_api import sync_playwright

WEB=Path(__file__).resolve().parents[1]/'web'
class Fixture(BaseHTTPRequestHandler):
 requests=[]
 def log_message(self,*_): pass
 def reply(self,value):
  raw=json.dumps(value).encode(); self.send_response(200); self.send_header('Content-Type','application/json'); self.send_header('Content-Length',str(len(raw))); self.end_headers(); self.wfile.write(raw)
 def do_GET(self):
  path=urlparse(self.path).path
  if path in ('/admin','/admin.html'):
   raw=(WEB/'admin.html').read_bytes(); self.send_response(200); self.send_header('Content-Type','text/html'); self.send_header('Content-Length',str(len(raw))); self.end_headers(); return self.wfile.write(raw)
  if path in ('/auth.js','/time.js','/select-ui.js','/host-trust.js','/scrollbars.css','/select-ui.css','/admin-ui.css'):
   raw=(WEB/path[1:]).read_bytes(); self.send_response(200); self.send_header('Content-Type','text/javascript' if path.endswith('.js') else 'text/css'); self.send_header('Content-Length',str(len(raw))); self.end_headers(); return self.wfile.write(raw)
  data={'/api/v1/auth/me':{'username':'fixture','role':'admin','platformAdmin':True,'expiresAt':'2099-01-01T00:00:00Z'},'/api/v1/schools':[],'/api/v1/canteens':[],'/api/v1/gateways':[],'/api/v1/devices':[],'/api/v1/organization-directory':[],'/api/v1/trash/organizations':[],'/api/v1/audits':[],'/api/v1/gateways/pending':[],'/api/v1/ssh-identities':[{'id':'identity-a','name':'管理员','username':'root','authType':'password'}],'/api/v1/devices/device-a':{'id':'device-a','name':'测试设备','currentIp':'10.2.0.8','webEnabled':False,'sshEnabled':False,'webProtocol':'https','webPort':8443,'sshPort':2222},'/api/v1/devices/device-a/ssh-settings':{'configured':True,'mode':'direct','port':2222,'username':'root'},'/api/v1/devices/device-a/ssh-host-trust':{'state':'untrusted'},'/api/v1/gateways/gateway-a/ssh-settings':{'configured':True,'mode':'identity','port':22,'identity':{'id':'identity-a'}},'/api/v1/gateways/gateway-a/ssh-host-trust':{'state':'trusted','fingerprint':'SHA256:fixture'}}
  self.reply(data.get(path,[]))
 def do_PUT(self):
  raw=self.rfile.read(int(self.headers.get('Content-Length','0'))); Fixture.requests.append((urlparse(self.path).path,json.loads(raw or '{}'))); self.reply({})

class DeviceServiceSettingsBrowserTest(unittest.TestCase):
 @classmethod
 def setUpClass(cls): cls.server=ThreadingHTTPServer(('127.0.0.1',0),Fixture); cls.thread=threading.Thread(target=cls.server.serve_forever,daemon=True); cls.thread.start(); cls.url=f'http://127.0.0.1:{cls.server.server_port}'
 @classmethod
 def tearDownClass(cls): cls.server.shutdown(); cls.thread.join(timeout=3); cls.server.server_close()
 def test_toggle_and_atomic_save(self):
  with sync_playwright() as p:
   browser=getattr(p,os.environ.get('PLAYWRIGHT_BROWSER','chromium')).launch(headless=True); page=browser.new_page(viewport={'width':1440,'height':900}); page.set_default_timeout(8000); errors=[]; page.on('pageerror',lambda e:errors.append(str(e))); page.goto(self.url+'/admin',wait_until='domcontentloaded'); page.locator('body.authenticated').wait_for(); page.evaluate("openDeviceSettings('device-a')"); dialog=page.locator('#sshSettingsDialog'); dialog.locator('#deviceServiceToggles').wait_for(); self.assertEqual(dialog.locator('#deviceWebEnabled').evaluate("n=>getComputedStyle(n).width"),'38px'); self.assertFalse(dialog.locator('#deviceWebEnabled').is_checked()); self.assertFalse(dialog.locator('#deviceSSHEnabled').is_checked()); self.assertTrue(dialog.locator('#deviceWebFields').is_hidden()); self.assertTrue(dialog.locator('#deviceSSHFields').is_hidden()); dialog.locator('#deviceSSHEnabled').check(); self.assertEqual(dialog.locator('#sshCredentialMode').input_value(),'direct','disabled SSH still reads retained credential metadata'); self.assertEqual(dialog.locator('#sshDirectUsername').input_value(),'root'); dialog.locator('#deviceWebEnabled').check(); self.assertFalse(dialog.locator('#deviceWebFields').is_hidden()); self.assertFalse(dialog.locator('#deviceSSHFields').is_hidden()); dialog.locator('#deviceWebPort').fill('443'); dialog.locator('#sshPort').fill('22'); out=Path('server-go/test-results'); out.mkdir(exist_ok=True); page.screenshot(path=str(out/'device-service-settings-1440x900.png'),full_page=True); dialog.locator('button[type="submit"]').click(); page.wait_for_timeout(300); self.assertEqual(Fixture.requests[-1],('/api/v1/devices/device-a/service-settings',{'web':{'enabled':True,'protocol':'https','port':443},'ssh':{'enabled':True,'port':22,'username':'root','authType':'password'}})); self.assertFalse(any('password' in body.get('ssh',{}) for _,body in Fixture.requests)); self.assertFalse(errors,errors); browser.close()
 def test_gateway_ssh_dialog_stays_ssh_only(self):
  with sync_playwright() as p:
   browser=getattr(p,os.environ.get('PLAYWRIGHT_BROWSER','chromium')).launch(headless=True); page=browser.new_page(); page.set_default_timeout(8000); errors=[]; page.on('pageerror',lambda e:errors.append(str(e))); page.goto(self.url+'/admin',wait_until='domcontentloaded'); page.locator('body.authenticated').wait_for(); page.evaluate("openGatewaySSHSettings('gateway-a')"); dialog=page.locator('#sshSettingsDialog'); dialog.get_by_text('网关 SSH 设置').wait_for(); self.assertTrue(dialog.locator('#deviceServiceToggles').is_hidden()); self.assertTrue(dialog.locator('#deviceWebFields').is_hidden()); self.assertFalse(dialog.locator('#deviceSSHFields').is_hidden()); self.assertEqual(dialog.locator('#sshPort').input_value(),'22'); self.assertIn('已保存信任',dialog.locator('#sshHostTrustStatus').inner_text()); self.assertFalse(errors,errors); browser.close()

if __name__=='__main__': unittest.main(verbosity=2)
