#!/usr/bin/env python3
"""Production page version-management and gateway-update browser coverage."""
import json,sys,unittest
sys.path.insert(0,'server-go/tests')
import settings_runtime_browser_test as runtime
from playwright.sync_api import sync_playwright
class OnlineUpdatesBrowserTest(unittest.TestCase):
 @classmethod
 def setUpClass(cls):
  runtime.SettingsRuntimeBrowserTest.setUpClass();cls.url=runtime.SettingsRuntimeBrowserTest.base_url
 @classmethod
 def tearDownClass(cls):runtime.SettingsRuntimeBrowserTest.tearDownClass()
 def test_version_management_and_gateway_updates(self):
  releases=[];calls=[];fail_upload=[False];hold_upload=[False];pending=[];disconnects=[0];terminal_version=['1.1.1'];state={'available':False,'status':'complete','currentVersion':'1.0.0','message':'已经是最新版本'}
  def release(v,arch='amd64',published=False):
   return {'id':str(v).replace('.','')*20,'manifest':{'version':v,'arch':arch,'minVersion':'1.0.0','notes':'应用升级 '+v,'files':[{'path':'usr/local/bin/canteen-agent','sha256':'b'*64,'mode':493}]},'packageSha256':'a'*64,'packageSize':12345678,'uploadedAt':'2026-10-21T10:00:00Z','signatureVerified':True,'published':published}
  def dispatch(route):
   r=route.request;path=r.url.split('/api/v1/admin/terminal-updates')[-1];calls.append((r.method,r.url));payload={}
   if '/admin/terminal-updates' in r.url:
    if r.method=='GET':payload=releases
    elif r.method=='POST' and not path:
     if hold_upload[0]:pending.append(route);return
     if fail_upload[0]:return route.fulfill(status=400,body='升级包签名无效')
     releases.append(release('1.2.3'));payload=releases[-1]
    elif path.endswith('/publish'):
     target=next(x for x in releases if x['id']==path.split('/')[1])
     for row in releases:
      if row['manifest']['arch']==target['manifest']['arch']:row['published']=False
     target['published']=True
    elif path.endswith('/withdraw'):next(x for x in releases if x['id']==path.split('/')[1])['published']=False
    elif r.method=='DELETE':releases[:]=[x for x in releases if x['id']!=path.split('/')[1]]
   elif r.url.endswith('/api/v1/terminal/info'):payload={'terminalVersion':terminal_version[0]}
   elif r.url.endswith('/api/v1/terminal/updates'):
    if disconnects[0]:
     disconnects[0]-=1;return route.fulfill(status=502,body='terminal unavailable')
    payload=state
   route.fulfill(status=200,content_type='application/json',body=json.dumps(payload))
  with sync_playwright() as p:
   browser=p.chromium.launch(headless=True);page=browser.new_page(viewport={'width':1440,'height':1000});errors=[];page.on('pageerror',lambda e:errors.append(str(e)))
   page.route('**/api/v1/admin/terminal-updates**',dispatch);page.route('**/api/v1/terminal-config/**',dispatch)
   page.goto(self.url+'/admin',wait_until='domcontentloaded');page.locator('body.authenticated').wait_for();page.locator('.nav [data-view=platform]').click();page.locator('[data-settings=platformVersions]').click();page.get_by_text('暂无升级包',exact=True).wait_for()
   page.get_by_text('上传升级包',exact=True).click();dialog=page.locator('#managementDialog');dialog.locator('input[type=file]').set_input_files({'name':'fixture.tar.gz','mimeType':'application/gzip','buffer':b'archive'});self.assertIn('fixture.tar.gz',dialog.inner_text());dialog.get_by_text('移除',exact=True).click();self.assertIn('尚未选择文件',dialog.inner_text());dialog.locator('input[type=file]').set_input_files({'name':'fixture.tar.gz','mimeType':'application/gzip','buffer':b'archive'})
   fail_upload[0]=True;dialog.get_by_role('button',name='上传',exact=True).click();page.get_by_text('保存失败：升级包签名无效',exact=True).wait_for();self.assertTrue(dialog.get_by_role('button',name='上传',exact=True).is_enabled());fail_upload[0]=False
   hold_upload[0]=True;dialog.get_by_role('button',name='上传',exact=True).click();page.wait_for_timeout(100);self.assertTrue(dialog.get_by_role('button',name='上传',exact=True).is_disabled());self.assertTrue(dialog.locator('input[type=file]').is_disabled());self.assertTrue(dialog.locator('progress').is_visible());self.assertEqual(len(pending),1);releases.append(release('1.2.3'));pending.pop().fulfill(status=200,content_type='application/json',body=json.dumps(releases[-1]));hold_upload[0]=False;page.locator('.version-card').wait_for();self.assertEqual(len(releases),1)
   page.get_by_text('查看详情',exact=True).click();self.assertIn('usr/local/bin/canteen-agent',dialog.inner_text());self.assertIn('a'*64,dialog.inner_text());dialog.locator('#managementDialogAccept').click()
   for label,accept in [('发布','确认发布'),('撤回','确认撤回')]:
    page.get_by_role('button',name=label,exact=True).click();dialog.get_by_role('button',name=accept,exact=True).click();page.wait_for_timeout(100)
   page.get_by_role('button',name='删除',exact=True).click();dialog.get_by_role('button',name='确认删除',exact=True).click();page.get_by_text('暂无升级包',exact=True).wait_for()
   releases.extend([release('2.0.0',published=True),release('1.9.0'),release('1.8.0','arm64')]);page.evaluate("TerminalVersions.render()");page.locator('.version-card').nth(2).wait_for();page.get_by_label('搜索版本或说明').fill('1.9');self.assertEqual(page.locator('.version-card').count(),1);page.get_by_label('搜索版本或说明').fill('');page.locator('select[aria-label=筛选架构]').select_option('arm64',force=True);self.assertEqual(page.locator('.version-card').count(),1);page.locator('select[aria-label=筛选架构]').select_option('',force=True);page.locator('select[aria-label=筛选发布状态]').select_option('published',force=True);self.assertEqual(page.locator('.version-card').count(),1);page.locator('select[aria-label=筛选发布状态]').select_option('',force=True)
   page.set_viewport_size({'width':390,'height':844});self.assertFalse(page.evaluate('document.documentElement.scrollWidth>innerWidth'));page.screenshot(path='server-go/tests/version-management-mobile.png',full_page=True);page.set_viewport_size({'width':1440,'height':1000});page.screenshot(path='server-go/tests/version-management-desktop.png',full_page=True)
   page.reload(wait_until='domcontentloaded');page.locator('[data-settings=platformVersions].active').wait_for();page.locator('.version-card').nth(2).wait_for()
   page.evaluate("resources.gateways=[{gatewayId:'unbound',connected:true},{gatewayId:'offline',canteenId:'dep',connected:false},{gatewayId:'online',canteenId:'dep',connected:true}];resources.gateways.forEach(g=>document.body.insertAdjacentHTML('beforeend',`<section data-gateway-update='${g.gatewayId}'>${gatewayUpdateButtons(g)}</section>`))")
   for id in ['unbound','offline']:
    buttons=page.locator(f'[data-gateway-update={id}] button');self.assertTrue(buttons.nth(0).is_disabled());self.assertTrue(buttons.nth(1).is_disabled())
   online=page.locator('[data-gateway-update=online]');online.get_by_text('检查更新',exact=True).click();self.assertTrue(online.get_by_text('处理中…',exact=True).is_disabled());page.wait_for_function("gatewayUpdateStates.get('online')?.status==='complete'");self.assertTrue(online.get_by_text('远程升级',exact=True).is_disabled());state.update(available=True,availableVersion='2.0.0');online.get_by_text('检查更新',exact=True).click();page.wait_for_function("gatewayUpdateStates.get('online')?.available===true");online.get_by_text('远程升级',exact=True).click();dialog.get_by_text('确认升级',exact=True).click();page.wait_for_timeout(100);self.assertTrue(any('/updates/start' in u for _,u in calls));self.assertEqual(page.evaluate("gatewayUpdateError(new Error('method not allowed'))"),'此终端尚不支持在线更新，请先部署支持在线更新的终端版本');legacy=page.evaluate("gatewayUpdateButtons({gatewayId:'legacy',agentVersion:'1.0.0',connected:true})");self.assertIn('当前版本 待读取',legacy.split('网关 Agent')[0]);self.assertIn('当前版本 1.0.0',legacy.split('网关 Agent')[1]);terminal_version[0]='1.1.1';page.evaluate("loadGatewayVersion(resources.gateways.find(g=>g.gatewayId==='online'))");self.assertEqual(page.evaluate("gatewayUpdateStates.get('online').currentVersion"),'1.1.1');terminal_version[0]='1.1.2';page.evaluate("loadGatewayVersion(resources.gateways.find(g=>g.gatewayId==='online'))");self.assertEqual(page.evaluate("gatewayUpdateStates.get('online').currentVersion"),'1.1.2');disconnects[0]=2;state.update(status='succeeded',currentVersion='1.1.2',available=False,availableVersion='',downloaded=False);page.evaluate("pollGatewayUpdate('online')");self.assertEqual(disconnects[0],0);self.assertEqual(page.evaluate("gatewayUpdateStates.get('online').status"),'succeeded');page.evaluate("document.querySelector('.management-refactor').innerHTML='<div class=\"gateway-access-grid platform-gateway-access-grid\">'+Array.from({length:3},()=>'<article class=\"gateway-access-card\">网关</article>').join('')+'</div>'");page.set_viewport_size({'width':1920,'height':1080});boxes=page.locator('.platform-gateway-access-grid .gateway-access-card').evaluate_all('(els)=>els.map(e=>({y:e.getBoundingClientRect().y,width:e.getBoundingClientRect().width}))');self.assertEqual(len(set(round(b['y']) for b in boxes)),1);self.assertTrue(all(b['width']>=320 for b in boxes));page.set_viewport_size({'width':390,'height':844});boxes=page.locator('.platform-gateway-access-grid .gateway-access-card').evaluate_all('(els)=>els.map(e=>e.getBoundingClientRect().y)');self.assertEqual(len(set(boxes)),3);self.assertFalse(page.evaluate('document.documentElement.scrollWidth>innerWidth'));self.assertFalse(errors,errors);browser.close()
if __name__=='__main__':unittest.main()
