#!/usr/bin/env python3
"""Real-Chromium coverage for operation-specific department dialog errors."""
import sys
import unittest

sys.path.insert(0, 'server-go/tests')
import settings_runtime_browser_test as runtime
from playwright.sync_api import sync_playwright

NAME = ''.join(map(chr, [0x8FD0, 0x7EF4, 0x90E8]))
DELETE_PREFIX = ''.join(map(chr, [0x65E0, 0x6CD5, 0x5220, 0x9664]))
SAVE_PREFIX = ''.join(map(chr, [0x4FDD, 0x5B58, 0x5931, 0x8D25]))
DELETE_REASON = ''.join(map(chr, [0x7F51, 0x5173, 0x7ED1, 0x5B9A, 0x672A, 0x89E3, 0x9664]))
EDIT_REASON = ''.join(map(chr, [0x4E0A, 0x7EA7, 0x90E8, 0x95E8, 0x4E0D, 0x53EF, 0x7528]))


class DepartmentDeleteDialogBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        runtime.SettingsRuntimeBrowserTest.setUpClass()
        cls.url = runtime.SettingsRuntimeBrowserTest.base_url

    @classmethod
    def tearDownClass(cls):
        runtime.SettingsRuntimeBrowserTest.tearDownClass()

    def test_delete_failure_is_not_labeled_as_save_failure(self):
        with sync_playwright() as playwright:
            browser = playwright.chromium.launch(headless=True)
            page = browser.new_page()
            page.set_default_timeout(5000)
            page.goto(self.url + '/admin', wait_until='domcontentloaded')
            page.locator('body.authenticated').wait_for()
            page.evaluate("""name => {
                ManagementSettings.state.organizationId='org-a';
                ManagementSettings.state.departments=[{id:'dept-org-a',name,state:'active'}];
                ManagementSettings.showDepartment('dept-org-a');
            }""", NAME)
            page.route('**/api/v1/departments/dept-org-a', lambda route: route.fulfill(
                status=409, content_type='text/plain; charset=utf-8',
                body=DELETE_REASON))
            page.evaluate("id => ManagementSettings.confirmDepartmentDelete(id)", 'dept-org-a')
            page.locator('#managementDeleteName').fill(NAME)
            page.locator('#managementDialogAccept').click()
            page.locator('#managementDialogHint').filter(has_text=DELETE_PREFIX + '：').wait_for()
            hint = page.locator('#managementDialogHint').text_content()
            self.assertEqual(hint, DELETE_PREFIX + '：' + DELETE_REASON)
            self.assertNotIn(SAVE_PREFIX, hint)
            browser.close()

    def test_department_edit_failure_keeps_save_failure_label(self):
        with sync_playwright() as playwright:
            browser = playwright.chromium.launch(headless=True)
            page = browser.new_page()
            page.set_default_timeout(5000)
            page.goto(self.url + '/admin', wait_until='domcontentloaded')
            page.locator('body.authenticated').wait_for()
            page.evaluate("""name => {
                ManagementSettings.state.organizationId='org-a';
                ManagementSettings.state.departments=[{id:'dept-org-a',name,state:'active'}];
                ManagementSettings.showDepartment('dept-org-a');
            }""", NAME)
            page.route('**/api/v1/departments/dept-org-a', lambda route: route.fulfill(
                status=409, content_type='text/plain; charset=utf-8', body=EDIT_REASON))
            page.evaluate("id => ManagementSettings.openDepartmentForm(id)", 'dept-org-a')
            page.locator('#managementDeptName').fill(NAME)
            page.locator('#managementDialogAccept').click()
            page.locator('#managementDialogHint').filter(has_text=SAVE_PREFIX + '：').wait_for()
            hint = page.locator('#managementDialogHint').text_content()
            self.assertEqual(hint, SAVE_PREFIX + '：' + EDIT_REASON)
            self.assertNotIn(DELETE_PREFIX, hint)
            browser.close()


if __name__ == '__main__':
    unittest.main(verbosity=2)
