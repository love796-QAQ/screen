import threading
from device_service_settings_browser_test import Fixture
from http.server import ThreadingHTTPServer
from playwright.sync_api import sync_playwright

server = ThreadingHTTPServer(('127.0.0.1', 0), Fixture)
threading.Thread(target=server.serve_forever, daemon=True).start()
try:
 with sync_playwright() as p:
  for engine in (p.chromium, p.webkit):
   browser = engine.launch(headless=True)
   page = browser.new_page()
   page.goto(f'http://127.0.0.1:{server.server_port}/admin')
   page.locator('body.authenticated').wait_for()
   page.wait_for_timeout(500)
   page.evaluate("""() => {ManagementSettings.state.roles=[{id:'r',name:'Custom name',systemKey:'readonly',permissions:[{action:'gateway.scan',scope:'organization'}],defaultScope:'organization',scopeOverrides:['gateway.scan']}];ManagementSettingsAccess.roleForm('r')}""")
   assert page.locator('#managementRoleDefaultScope').input_value() == 'organization'
   dialog_events = [0]
   page.on('dialog', lambda dialog: dialog_events.__setitem__(0, dialog_events[0] + 1))
   page.locator('#roleResetDefaults').click()
   assert page.locator('#managementDialogHint').text_content() == '已恢复默认权限和数据范围，保存后生效。'
   assert dialog_events[0] == 0
   assert page.locator('#managementRoleDefaultScope').input_value() == 'subtree'
   assert page.locator('[data-role-permission] input:checked').count() == 5
   assert page.locator('#managementRoleName').input_value() == 'Custom name'
   assert page.locator('[data-role-custom]:visible').count() == 0
   assert page.evaluate("ManagementSettings.state.roles[0].permissions[0].action") == 'gateway.scan'
   page.evaluate("ManagementSettings.closeDialog();ManagementSettingsAccess.roleForm('r')")
   assert page.locator('#managementRoleDefaultScope').input_value() == 'organization'
   saved_requests=[]
   def respond(route):
    if route.request.method == 'PATCH': saved_requests.append(route.request.post_data_json)
    route.fulfill(json=[])
   page.route('**/api/v1/organizations/**', respond)
   page.evaluate("ManagementSettings.state.organizationId='o'")
   page.locator('#roleResetDefaults').click()
   page.locator('#managementDialogAccept').click()
   page.wait_for_timeout(200)
   assert dialog_events[0] == 0
   saved = saved_requests[-1]
   assert len(saved['permissions']) == 5 and saved['scopeOverrides'] == []
   assert all(x['scope'] == 'subtree' for x in saved['permissions'])
   page.route('**/api/v1/organizations/o/roles', lambda route: route.fulfill(json=[{'id':'c','name':'Custom'},{'id':'r','name':'Read only','systemKey':'readonly'},{'id':'p','name':'Operator','systemKey':'operator'},{'id':'a','name':'Organization administrator','systemKey':'org_admin'}]))
   page.evaluate("ManagementSettings.state.activeTab='roles';const box=document.createElement('div');box.className='management-refactor';document.body.append(box);ManagementSettingsAccess.roles()")
   page.locator('.management-role-summary').first.wait_for(state='attached')
   assert page.locator('.management-role-summary h4').all_text_contents() == ['组织管理员','运维人员','只读人员','Custom']
   page.evaluate("ManagementSettingsAccess.roleForm('a')")
   assert not page.locator('#managementDialog').is_visible()
   page.evaluate("ManagementSettingsAccess.roleForm('r')")
   page.evaluate("ManagementSettings.closeDialog();ManagementSettingsAccess.roleForm()")
   assert page.locator('#roleResetDefaults').count() == 0
   browser.close()
   print(engine.name, 'PASS reset, cancel, presets, custom role')
finally:
 server.shutdown()
