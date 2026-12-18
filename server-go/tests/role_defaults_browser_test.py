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
   page.evaluate("""() => {
    ManagementSettings.closeDialog();
    ManagementSettings.state.roles = [{
     id:'custom', name:'Existing custom role',
     permissions:[{action:'gateway.scan',scope:'organization'},{action:'device.read',scope:'subtree'}]
    }];
    ManagementSettingsAccess.roleSummary('custom');
   }""")
   summary = page.locator('#managementDialogBody')
   assert summary.locator('dt').all_text_contents() == ['整个组织', '本部门及下级部门']
   assert summary.locator('dd').all_text_contents() == ['扫描网关', '查看设备']
   assert summary.locator('input').count() == 0
   page.locator('#managementDialogAccept').click()
   assert page.locator('[data-action="gateway.scan"] input').is_checked()
   page.evaluate("ManagementSettings.closeDialog();ManagementSettingsAccess.createRole()")
   assert page.locator('#managementRolePreset').input_value() == ''
   page.locator('#managementRoleName').fill('New read-only role')
   page.locator('#managementRolePreset').select_option('readonly')
   page.locator('#managementRoleDefaultScope').select_option('self_department')
   assert '查看设备' in page.locator('#managementRolePresetPreview').text_content()
   assert '扫描网关' not in page.locator('#managementRolePresetPreview').text_content()
   with page.expect_request(lambda request: request.method == 'POST' and request.url.endswith('/organizations/o/roles')) as request:
    page.locator('#managementDialogAccept').click()
   body = request.value.post_data_json
   assert body['name'] == 'New read-only role'
   assert body['defaultScope'] == 'self_department' and body['scopeOverrides'] == []
   assert {p['action'] for p in body['permissions']} == {
    'organization.read', 'department.read', 'gateway.read', 'device.read', 'audit.read'
   }
   assert all(p['scope'] == 'self_department' for p in body['permissions'])
   page.locator('#managementDialog').wait_for(state='hidden')
   page.evaluate("""() => {
    const state=ManagementSettings.state;
    state.departments=[{id:'one',name:'First',state:'active'},{id:'two',name:'Second',state:'active'}];
    state.roles=[{id:'role',name:'Operator',systemKey:'operator'}];
    state.members=[{userId:'user',departmentId:'one',state:'active',roles:[{id:'role'}]}];
    ManagementSettingsAccess.memberForm('user');
   }""")
   mode = page.locator('#managementMemberAccessMode')
   departments = page.locator('#managementMemberAccessDepartments')
   assert mode.input_value() == 'role' and not departments.is_visible()
   mode.select_option('departments')
   assert departments.is_visible()
   departments.locator('input[value="one"]').check()
   departments.locator('input[value="two"]').check()
   with page.expect_request(lambda request: request.method == 'PATCH' and request.url.endswith('/organizations/o/members/user')) as request:
    page.locator('#managementDialogAccept').click()
   assert request.value.post_data_json['accessDepartmentIds'] == ['one','two']
   browser.close()
   print(engine.name, 'PASS role presets and member department selection')
finally:
 server.shutdown()
