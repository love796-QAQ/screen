"""Opt-in real noVNC browser check against TestDesktopBrowserFixture on loopback."""
import json,time,urllib.request
from pathlib import Path
from playwright.sync_api import sync_playwright
base='http://127.0.0.1:18089'
art=Path(__file__).resolve().parents[2]/'deploy-artifacts/desktop-preview';art.mkdir(parents=True,exist_ok=True)
def state(): return json.load(urllib.request.urlopen(base+'/__state'))
try:
 with sync_playwright() as p:
  browser=p.chromium.launch()
  for mobile,dpr in [(True,3),(True,2),(False,1.25),(False,1)]:
   page=browser.new_page(viewport={'width':393,'height':852} if mobile else {'width':1440,'height':1000},is_mobile=mobile,has_touch=mobile,device_scale_factor=dpr)
   screenshots=[];errors=[]
   page.on('pageerror',lambda error:errors.append(str(error)))
   page.on('request',lambda r:screenshots.append(r.url) if '/remote/screen' in r.url else None)
   page.goto(base)
   page.locator('[data-page="remote"]').click()
   page.wait_for_function("document.getElementById('remoteStatus').textContent === '实时桌面已连接。'",timeout=15000)
   canvas=page.locator('#desktopMount canvas');canvas.wait_for(state='visible')
   page.wait_for_function("(() => {const c=document.querySelector('#desktopMount canvas');return c && c.getContext('2d').getImageData(100,100,1,1).data[0]>200;})()",timeout=12000)
   assert state()['active']
   assert page.evaluate('document.documentElement.scrollWidth')<= (393 if mobile else 1440)
   page.screenshot(path=str(art/('mobile.png' if mobile else 'desktop.png')),full_page=True)
   native_size=canvas.evaluate('c=>[c.width,c.height]')
   for width,height in [(1280,800),(1920,1080),(3840,2160)]:
    canvas.evaluate('(c,size)=>{c.width=size[0];c.height=size[1]}',[width,height])
    page.wait_for_timeout(100)
    frame=page.locator('#remoteFrame').bounding_box()
    assert abs(frame['width']/frame['height']-width/height)<0.01,(frame,width,height)
    shown=canvas.bounding_box()
    for edge in ['x','y','width','height']:
     assert abs(frame[edge]-shown[edge])<0.05,(dpr,edge,frame,shown)
   canvas.evaluate('(c,size)=>{c.width=size[0];c.height=size[1]}',native_size)
   if not mobile and dpr==1:
    assert state()['testWindowAlive']
    canvas.click(position={'x':100,'y':80})
    page.keyboard.press('Enter')
    page.wait_for_timeout(500)
    assert not state()['testWindowAlive'],state()
    page.wait_for_timeout(5000)
    assert not screenshots,screenshots
   page.locator('[data-page="network"]').click()
   for i in range(60):
    if not state()['active']:break
    time.sleep(.05)
   assert not state()['active'],state()
   assert not errors,errors
   page.close()
  browser.close()
 print('PASS: actual noVNC/RFB desktop+mobile canvas, native keyboard, no screenshot polling, disconnect cleanup')
finally:
 try: urllib.request.urlopen(base+'/__stop').read()
 except OSError: pass
