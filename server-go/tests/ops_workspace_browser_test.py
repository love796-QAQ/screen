#!/usr/bin/env python3
"""Real-browser acceptance coverage for the organization-scoped operations workspace."""
from __future__ import annotations
import json, os, threading, unittest
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlparse
from playwright.sync_api import sync_playwright

WEB=Path(__file__).resolve().parents[1]/'web'
class Fixture(BaseHTTPRequestHandler):
 scan_status='running'
 scan_posts=0
 scan_poll_error=False
 def log_message(self,*_): pass
 def json(self,value):
  data=json.dumps(value).encode(); self.send_response(200); self.send_header('Content-Type','application/json'); self.send_header('Content-Length',str(len(data))); self.end_headers(); self.wfile.write(data)
 def file(self,path,typ):
  data=path.read_bytes(); self.send_response(200); self.send_header('Content-Type',typ); self.send_header('Content-Length',str(len(data))); self.end_headers(); self.wfile.write(data)
 def do_GET(self):
  path=urlparse(self.path).path
  if path in ('/admin','/admin.html'): return self.file(WEB/'admin.html','text/html')
  if path in ('/headscale.js','/auth.js','/time.js','/select-ui.js','/host-trust.js','/scrollbars.css','/select-ui.css','/admin-ui.css'): return self.file(WEB/path[1:],'text/javascript' if path.endswith('.js') else 'text/css')
  data={'/api/v1/auth/me':{'username':'fixture','role':'admin','platformAdmin':True,'expiresAt':'2099-01-01T00:00:00Z'},'/api/v1/schools':[{'id':'org-a','name':'当前组织'},{'id':'org-b','name':'外部组织'}],'/api/v1/canteens':[{'id':'dept-root','schoolId':'org-a','name':'总务部'},{'id':'dept-child','schoolId':'org-a','name':'后勤组'},{'id':'dept-b','schoolId':'org-b','name':'外部部门'}],'/api/v1/gateways':[{'gatewayId':'gw-a1','canteenId':'dept-root','name':'A 网关','lanIp':'10.1.0.2','status':'online'},{'gatewayId':'gw-a2','canteenId':'dept-child','name':'B 网关','lanIp':'10.1.0.3','status':'offline'},{'gatewayId':'gw-b','canteenId':'dept-b','name':'不可见网关','lanIp':'10.9.0.2','status':'online'}],'/api/v1/devices':[{'id':'dev-a','gatewayId':'gw-a1','currentIp':'10.1.0.30','isFixed':True,'status':'online'}],'/api/v1/organization-directory':[{'id':'org-a','name':'当前组织','active':True},{'id':'org-b','name':'外部组织'}],'/api/v1/trash/organizations':[],'/api/v1/audits':[],'/api/v1/gateways/pending':[]}
  if path=='/api/v1/organizations/org-a/departments': return self.json([{'id':'dept-root','name':'总务部','state':'active'},{'id':'dept-child','name':'后勤组','parentId':'dept-root','state':'active'}])
  if path.startswith('/api/v1/organizations/'): return self.json([])
  if path.startswith('/api/v1/scans') and 'gatewayId=gw-a1' in self.path:
   if self.__class__.scan_poll_error: self.send_response(503); self.end_headers(); return
   scans=[] if self.__class__.scan_status=='none' else [{'id':'scan-a1','gatewayId':'gw-a1','status':self.__class__.scan_status,'createdAt':'2099-01-01T00:00:00Z'}]
   return self.json(scans)
  if path.startswith('/api/v1/scans'): return self.json([])
  return self.json(data.get(path,[]))
 def do_POST(self):
  if urlparse(self.path).path=='/api/v1/scans':
   self.__class__.scan_posts+=1; self.__class__.scan_status='queued'
   return self.json({'id':'scan-a1','gatewayId':'gw-a1','status':'queued','createdAt':'2099-01-01T00:00:00Z'})
  self.send_response(404); self.end_headers()
class OpsWorkspaceBrowserTest(unittest.TestCase):
 @classmethod
 def setUpClass(cls): cls.server=ThreadingHTTPServer(('127.0.0.1',0),Fixture); cls.thread=threading.Thread(target=cls.server.serve_forever,daemon=True); cls.thread.start(); cls.url=f'http://127.0.0.1:{cls.server.server_port}'
 @classmethod
 def tearDownClass(cls): cls.server.shutdown(); cls.thread.join(timeout=3); cls.server.server_close()
 def test_topbar_alignment_and_organization_picker(self):
  with sync_playwright() as p:
   browser=p.chromium.launch(headless=True)
   page=browser.new_page()
   page.set_default_timeout(4000)
   page.goto(self.url+'/admin')
   page.locator('body.authenticated').wait_for()
   for width in (320,390,768,981,1440):
    with self.subTest(width=width):
     page.set_viewport_size({'width':width,'height':844})
     size=44 if width<=980 else 40
     picker=page.locator('#globalOrganizationControl .select-ui')
     org=picker.bounding_box()
     self.assertEqual(org['height'],size)
     for target in ('#profileMenu summary','.account-refresh'):
      button=page.locator(target)
      box=button.bounding_box()
      self.assertEqual((box['width'],box['height'],box['y']),(size,size,org['y']))
      icon=button.locator('svg').bounding_box()
      self.assertEqual((icon['width'],icon['height']),(20,20))
      for axis,length in [('x','width'),('y','height')]:
       self.assertAlmostEqual(box[axis]+size/2,icon[axis]+icon[length]/2,delta=.5)
     picker.click()
     menu=page.locator('.select-ui-list:visible')
     self.assertAlmostEqual(org['width'],menu.bounding_box()['width'],delta=1)
     page.keyboard.press('Escape')
     self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'),width)
     page.locator('.nav [data-view=platform]').click()
     page.locator('#globalOrganizationControl').wait_for(state='hidden')
     refresh=page.locator('.account-refresh').bounding_box()
     profile=page.locator('#profileMenu summary').bounding_box()
     self.assertAlmostEqual(profile['x']-refresh['x']-size,8,delta=.5)
     self.assertAlmostEqual(profile['y'],refresh['y'],delta=.5)
     page.locator('.nav [data-view=overview]').click()
     picker.wait_for()
   browser.close()
 def test_phone_actions_and_settings(self):
  with sync_playwright() as p:
   browser=p.chromium.launch(headless=True)
   page=browser.new_page(viewport={'width':375,'height':760},is_mobile=True,has_touch=True)
   page.set_default_timeout(3500)
   errors=[]
   page.on('pageerror',lambda e:errors.append(str(e)))
   page.goto(self.url+'/admin')
   page.locator('body.authenticated').wait_for()
   page.locator('.nav [data-view=canteen]').tap()
   page.locator('#opsSearchFilter').fill('10.1.0.2')
   page.wait_for_function("() => location.hash.includes('10.1.0.2')")
   page.locator('[data-station="gw-a1"]').tap()
   page.locator('.gw-more').wait_for()
   self.assertFalse(page.locator('.ops-filters').is_visible())
   page.locator('.gw-more').tap()
   sheet=page.locator('dialog.action-sheet[open]')
   self.assertIn('网络诊断',sheet.inner_text())
   sheet.locator('.sheet-cancel').tap()
   page.locator('.fixed-row .device-action-trigger').tap()
   sheet.get_by_role('button',name='详情').tap()
   page.locator('#deviceDialog[open]').wait_for()
   page.keyboard.press('Escape')
   self.assertFalse(sheet.is_visible())
   page.evaluate('scrollTo(0,document.documentElement.scrollHeight)')
   self.assertLessEqual(page.locator('.gateway-devices details summary').evaluate('e=>e.getBoundingClientRect().bottom'),page.locator('.nav').bounding_box()['y'])
   page.locator('.ops-back button').tap()
   self.assertEqual(page.locator('#opsSearchFilter').input_value(),'10.1.0.2')
   page.locator('.nav [data-view=settings]').tap()
   page.locator('.settings-tabs .select-ui').tap()
   page.locator('.select-ui-list:visible [data-option-index="1"]').tap()
   page.wait_for_function("() => location.hash.includes('tab=members')")
   self.assertEqual(page.locator('.settings-tabs .select-ui').inner_text(),'组织成员')
   self.assertFalse(errors,errors)
   browser.close()
 def test_appearance_follows_system_and_persists_override(self):
  with sync_playwright() as p:
   browser=p.chromium.launch(headless=True)
   page=browser.new_page(viewport={'width':390,'height':844},color_scheme='light')
   page.set_default_timeout(5000)
   page.goto(self.url+'/admin')
   page.locator('body.authenticated').wait_for()
   background=lambda: page.evaluate("getComputedStyle(document.body).backgroundColor")
   light=background()
   page.emulate_media(color_scheme='dark')
   dark=background()
   self.assertNotEqual(light,dark)
   self.assertFalse(page.locator('.appearance [data-mode="light"]').is_visible())
   page.locator('#profileMenu summary').click()
   page.locator('[data-mode="light"]').click()
   page.reload()
   page.locator('body.authenticated').wait_for()
   self.assertEqual(background(),light)
   page.locator('#profileMenu summary').click()
   page.locator('[data-mode="auto"]').click()
   self.assertEqual(background(),dark)
   self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'),390)
   browser.close()
 def test_multi_gateway_screenshot_and_single_detail(self):
  with sync_playwright() as p:
   Fixture.scan_status='running'
   browser=getattr(p,os.environ.get('PLAYWRIGHT_BROWSER','chromium')).launch(headless=True); page=browser.new_page(viewport={'width':1440,'height':768}); page.set_default_timeout(8000); errors=[]; page.on('pageerror',lambda e: errors.append(str(e))); page.goto(self.url+'/admin',wait_until='domcontentloaded'); page.locator('body.authenticated').wait_for(); page.locator('.nav [data-view="canteen"]').click(); page.wait_for_timeout(800); self.assertEqual(page.locator('#canteenOps .gateway-card').count(),2,'errors='+repr(errors)+' state='+repr(page.evaluate('ManagementSettings.state'))+' workspace='+page.locator('#canteenOps').inner_text()); self.assertEqual(page.locator('#canteenOps').get_by_text('不可见网关').count(),0,errors)
   out=Path('server-go/test-results'); out.mkdir(exist_ok=True); page.screenshot(path=str(out/'ops-workspace-1440x768.png'),full_page=True)
   search=page.locator('#opsSearchFilter'); search.fill('10.1.0.2'); self.assertTrue(search.evaluate('node=>document.activeElement===node')); page.wait_for_timeout(250); page.locator('#canteenOps .gateway-workspace').wait_for(); self.assertIn('A 网关',page.locator('#canteenOps').inner_text()); self.assertIn('部门：总务部',page.locator('#canteenOps').inner_text()); self.assertEqual(page.get_by_text('返回网关列表',exact=False).count(),1); page.screenshot(path=str(out/'ops-workspace-single-detail-1440x768.png'),full_page=True); page.set_viewport_size({'width':768,'height':1024}); page.wait_for_timeout(150); self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'),page.evaluate('window.innerWidth'),'page has horizontal overflow'); page.screenshot(path=str(out/'ops-workspace-single-detail-768x1024.png'),full_page=True); page.get_by_text('返回网关列表',exact=False).click(); self.assertEqual(search.input_value(),'10.1.0.2'); self.assertEqual(page.locator('#canteenOps .gateway-card').count(),1); self.assertIn('A 网关',page.locator('#canteenOps .gateway-card').inner_text()); page.locator('#canteenOps .gateway-card').get_by_role('button',name='进入网关').click(); page.get_by_text('返回网关列表',exact=False).wait_for(); page.evaluate("resources.gateways=resources.gateways.filter(g=>g.gatewayId==='gw-a1')"); search.fill(''); page.wait_for_timeout(250); page.locator('#canteenOps .gateway-workspace').wait_for(); self.assertEqual(page.get_by_text('返回网关列表',exact=False).count(),0,'the only authorized gateway must not offer a pointless return'); search.fill('no-such-gateway'); page.wait_for_timeout(250); self.assertIn('没有符合当前筛选条件',page.locator('#canteenOps').inner_text()); self.assertFalse(errors,errors); browser.close()
 def test_completed_scan_notice_hides_after_four_seconds(self):
  with sync_playwright() as p:
   Fixture.scan_status='running'
   browser=p.chromium.launch(headless=True); page=browser.new_page(viewport={'width':1440,'height':768}); page.set_default_timeout(9000); errors=[]; page.on('pageerror',lambda e: errors.append(str(e))); page.goto(self.url+'/admin',wait_until='domcontentloaded'); page.locator('body.authenticated').wait_for(); page.locator('.nav [data-view="canteen"]').click(); page.locator('#opsSearchFilter').fill('A 网关'); page.locator('#canteenOps .gateway-workspace').wait_for(); running=page.locator('.gateway-scan-progress.is-running'); running.wait_for(); self.assertEqual(running.locator('.gateway-scan-label').inner_text(),'扫描中'); self.assertTrue(running.locator('.gateway-scan-label').evaluate('e=>e.scrollWidth<=e.clientWidth')); self.assertEqual(page.locator('.gateway-scan-control').bounding_box()['y'],page.get_by_role('button',name='网络诊断').bounding_box()['y']); out=Path('server-go/test-results'); out.mkdir(exist_ok=True); page.screenshot(path=str(out/'scan-progress-running.png'),full_page=True); Fixture.scan_status='completed'; page.get_by_text('已完成',exact=True).wait_for(timeout=5000); self.assertTrue(page.get_by_text('已完成',exact=True).is_visible()); page.screenshot(path=str(out/'scan-progress-completed.png'),full_page=True); page.wait_for_timeout(4200); self.assertEqual(page.get_by_text('已完成',exact=True).count(),0); self.assertFalse(page.get_by_role('button',name='扫描局域网').is_disabled()); self.assertFalse(errors,errors); browser.close()
 def test_first_scan_click_updates_workspace_and_recovers_after_reload(self):
  with sync_playwright() as p:
   Fixture.scan_status='completed'; Fixture.scan_posts=0; Fixture.scan_poll_error=False
   browser=p.chromium.launch(headless=True); page=browser.new_page(); page.set_default_timeout(9000); errors=[]; page.on('pageerror',lambda e: errors.append(str(e)))
   page.goto(self.url+'/admin',wait_until='domcontentloaded'); page.locator('body.authenticated').wait_for(); page.locator('.nav [data-view="canteen"]').click(); page.locator('#opsSearchFilter').fill('10.1.0.2'); page.locator('#canteenOps .gateway-workspace').wait_for(); page.wait_for_timeout(800)
   scan=page.get_by_role('button',name='扫描局域网'); self.assertTrue(scan.is_visible()); scan.click(); page.locator('#scanDialogSave').click(); queued=page.locator('.gateway-scan-progress.is-queued'); queued.wait_for(); self.assertEqual(page.get_by_role('button',name='扫描局域网').count(),0); self.assertEqual(queued.evaluate('e=>getComputedStyle(e).backgroundColor'),'rgba(0, 0, 0, 0)'); self.assertEqual(Fixture.scan_posts,1)
   Fixture.scan_status='running'; page.locator('.gateway-scan-progress.is-running').wait_for(timeout=5000); Fixture.scan_poll_error=True; page.wait_for_timeout(2700); self.assertTrue(page.locator('.gateway-scan-progress.is-running').is_visible()); self.assertEqual(page.get_by_role('button',name='扫描局域网').count(),0); self.assertFalse(errors,errors)
   Fixture.scan_poll_error=False; page.reload(wait_until='domcontentloaded'); page.locator('body.authenticated').wait_for(); page.locator('.nav [data-view="canteen"]').click(); page.locator('#opsSearchFilter').fill('10.1.0.2'); page.locator('#canteenOps .gateway-workspace').wait_for(); page.wait_for_timeout(800); page.locator('.gateway-scan-progress.is-running').wait_for(); Fixture.scan_status='completed'; page.locator('.gateway-scan-progress.is-completed').wait_for(timeout=5000); self.assertEqual(page.get_by_role('button',name='扫描局域网').count(),0); page.wait_for_timeout(4200); self.assertTrue(page.get_by_role('button',name='扫描局域网').is_visible()); page.locator('.nav [data-view="overview"]').click(); self.assertFalse(page.locator('.gateway-scan-progress').is_visible()); self.assertFalse(errors,errors); browser.close()
 def test_switch_to_single_gateway_and_smooth_progress(self):
  with sync_playwright() as p:
   Fixture.scan_status='running'; Fixture.scan_poll_error=False
   browser=p.chromium.launch(); page=browser.new_page(); page.set_default_timeout(6000)
   page.route('**/api/v1/organizations/org-b/departments',lambda r:r.fulfill(json=[{'id':'dept-b','schoolId':'org-b','name':'外部部门','state':'active'}]))
   page.goto(self.url+'/admin#canteen')
   page.locator('.gateway-card').first.wait_for()
   page.evaluate("ManagementSettings.switchOrganization('org-b')")
   page.get_by_role('button',name='扫描局域网').wait_for()
   page.evaluate("ManagementSettings.switchOrganization('org-a')")
   page.evaluate("openGatewayWorkspace('gw-a1')")
   bar=page.locator('.is-running .gateway-scan-track i')
   bar.wait_for()
   bar.evaluate('e=>window.scanTrack=e')
   page.wait_for_timeout(2750)
   self.assertTrue(bar.evaluate("e=>window.scanTrack===e && getComputedStyle(e).animationDirection==='alternate'"))
   browser.close()
 def test_direct_workspace_reload_loads_scan_state(self):
  with sync_playwright() as p:
   Fixture.scan_status='none'; Fixture.scan_poll_error=False
   browser=p.chromium.launch(headless=True); page=browser.new_page(); page.set_default_timeout(12000)
   page.route('**/api/v1/gateways',lambda route: route.fulfill(json=[{'gatewayId':'gw-a1','canteenId':'dept-root','name':'A gateway','status':'online'}]))
   page.goto(self.url+'/admin#canteen',wait_until='domcontentloaded')
   page.locator('body.authenticated').wait_for()
   page.get_by_role('button',name='扫描局域网').wait_for()
   page.reload(wait_until='domcontentloaded')
   page.get_by_role('button',name='扫描局域网').wait_for()
   self.assertEqual(page.locator('.gateway-scan-progress.is-queued').count(),0)
   browser.close()
if __name__=='__main__': unittest.main(verbosity=2)
