#!/usr/bin/env python3
"""Browser acceptance for the compact operations filter toolbar."""
from __future__ import annotations
import os, threading, unittest
from http.server import ThreadingHTTPServer
from pathlib import Path
from playwright.sync_api import sync_playwright
from ops_workspace_browser_test import Fixture

class OpsFilterLayoutBrowserTest(unittest.TestCase):
 def setUp(self):
  self.server=ThreadingHTTPServer(('127.0.0.1',0),Fixture); self.thread=threading.Thread(target=self.server.serve_forever,daemon=True); self.thread.start(); self.url=f'http://127.0.0.1:{self.server.server_port}'
 def tearDown(self): self.server.shutdown(); self.thread.join(timeout=3); self.server.server_close()
 def test_compact_search_and_equal_trigger_menu_width(self):
  browser_name=os.environ.get('PLAYWRIGHT_BROWSER','chromium')
  with sync_playwright() as p:
   browser=getattr(p,browser_name).launch(headless=True); page=browser.new_page(viewport={'width':1440,'height':768}); page.goto(self.url+'/admin',wait_until='domcontentloaded'); page.locator('body.authenticated').wait_for(); page.locator('.nav [data-view="canteen"]').click(); page.wait_for_timeout(400)
   search=page.locator('.ops-search'); self.assertGreaterEqual(search.bounding_box()['width'],240); self.assertAlmostEqual(search.bounding_box()['width'],page.locator('.ops-filters').bounding_box()['width']-38,delta=1)
   trigger=page.locator('#canteenOpsSelect + .select-ui'); trigger.click(); menu=page.locator('.select-ui-list:not([hidden])'); selected=menu.locator('.select-ui-option[aria-selected="true"]'); self.assertEqual(selected.inner_text(),'全部可见部门')
   self.assertLess(abs(trigger.bounding_box()['width']-menu.bounding_box()['width']),1,'menu must use the trigger border-box width')
   self.assertLessEqual(trigger.evaluate('node=>node.scrollHeight'),trigger.evaluate('node=>node.clientHeight'),'selected department wrapped')
   self.assertAlmostEqual(trigger.bounding_box()['height'],page.locator('#opsStatusFilter + .select-ui').bounding_box()['height'],delta=1)
   self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'),page.evaluate('innerWidth'))
   trigger.click(); status=page.locator('#opsStatusFilter + .select-ui'); status.click(); status_menu=page.locator('.select-ui-list:not([hidden])'); self.assertLessEqual(status_menu.evaluate('node=>node.scrollHeight'),status_menu.evaluate('node=>node.clientHeight'),'three status options must not scroll'); self.assertLess(abs(status.bounding_box()['width']-status_menu.bounding_box()['width']),1); status.click()
   page.evaluate("""() => { const select=document.querySelector('#opsStatusFilter'); for(let i=0;i<12;i++)select.add(new Option('状态回归长列表 '+i,'test-'+i)); SelectUI.refresh(select); }""")
   status.click(); status_menu=page.locator('.select-ui-list:not([hidden])'); self.assertGreater(status_menu.evaluate('node=>node.scrollHeight'),status_menu.evaluate('node=>node.clientHeight'),'long lists retain scrolling'); self.assertLess(abs(status.bounding_box()['width']-status_menu.bounding_box()['width']),1); status.click()
   dialog_metrics=page.evaluate("""() => { const dialog=document.createElement('dialog'), select=document.createElement('select'); select.innerHTML='<option selected>全部状态</option><option>在线</option><option>离线</option>'; dialog.append(select); document.body.append(dialog); dialog.showModal(); const ui=SelectUI.make(select); ui.show(); const value={scroll:ui.list.scrollHeight,client:ui.list.clientHeight,width:ui.list.getBoundingClientRect().width,trigger:ui.box.getBoundingClientRect().width}; ui.destroy(); dialog.close(); dialog.remove(); return value; }""")
   self.assertLessEqual(dialog_metrics['scroll'],dialog_metrics['client'],'dialog short list must not scroll'); self.assertLess(abs(dialog_metrics['width']-dialog_metrics['trigger']),1)
   out=Path('server-go/test-results'); out.mkdir(exist_ok=True); page.screenshot(path=str(out/f'ops-filter-open-{browser_name}-1440x768.png'),full_page=True)
   page.set_viewport_size({'width':1920,'height':768}); page.wait_for_timeout(120); trigger.click(); menu=page.locator('.select-ui-list:not([hidden])'); self.assertLess(abs(trigger.bounding_box()['width']-menu.bounding_box()['width']),1); trigger.click()
   page.evaluate("""() => { document.documentElement.style.fontSize='125%'; const select=document.querySelector('#canteenOpsSelect'); select.add(new Option('这是一个用于窄屏宽度回归检查的超长部门名称')); SelectUI.refresh(select); }""")
   for width in (1440,768):
    page.set_viewport_size({'width':width,'height':1024}); page.wait_for_timeout(120)
    if width==768:
     self.assertFalse(trigger.is_visible())
     page.locator('.filter-toggle').click()
    trigger.click(); menu=page.locator('.select-ui-list:not([hidden])'); self.assertLess(abs(trigger.bounding_box()['width']-menu.bounding_box()['width']),1); self.assertLessEqual(trigger.evaluate('node=>node.scrollHeight'),trigger.evaluate('node=>node.clientHeight')); self.assertAlmostEqual(trigger.bounding_box()['height'],page.locator('#opsStatusFilter + .select-ui').bounding_box()['height'],delta=1); self.assertLessEqual(page.evaluate('document.documentElement.scrollWidth'),page.evaluate('innerWidth')); trigger.click()
   self.assertLessEqual(page.locator('.ops-search').bounding_box()['width'],420); page.screenshot(path=str(out/f'ops-filter-tablet-{browser_name}-768x1024.png'),full_page=True); browser.close()

if __name__=='__main__': unittest.main(verbosity=2)
