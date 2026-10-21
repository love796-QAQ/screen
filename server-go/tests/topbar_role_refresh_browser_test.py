#!/usr/bin/env python3
"""Chromium coverage for stable top-bar roles across view navigation."""
import json
import sys
import time
import unittest
from urllib.parse import urlparse

sys.path.insert(0, "server-go/tests")
import settings_runtime_browser_test as runtime
from playwright.sync_api import sync_playwright


class TopbarRoleRefreshBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        runtime.SettingsRuntimeBrowserTest.setUpClass()
        cls.url = runtime.SettingsRuntimeBrowserTest.base_url

    @classmethod
    def tearDownClass(cls):
        runtime.SettingsRuntimeBrowserTest.tearDownClass()

    def test_navigation_keeps_role_but_switch_and_refresh_update_it(self):
        for platform_admin in (False, True):
            calls, roles = [], {"a": "org_admin", "b": "readonly"}

            def dispatch(route):
                parsed = urlparse(route.request.url)
                path = parsed.path
                calls.append(path + ("?" + parsed.query if parsed.query else ""))
                payload = []
                if path == "/api/v1/auth/me": payload = {"username":"tester","role":"admin","platformAdmin":platform_admin}
                elif path == "/api/v1/auth/activity": payload = {}
                elif path in ("/api/v1/organization-directory", "/api/v1/organizations"): payload = [{"id":"a","name":"A","state":"active"},{"id":"b","name":"B","state":"active"}]
                elif path.endswith("/my-role-summary"):
                    org = "a" if "/a/" in path else "b"
                    payload = {"roles":[{"systemKey":roles[org]}]}
                elif path.endswith(("/departments", "/members", "/roles", "/trash")) or path.startswith("/api/v1/ssh-identities") or path == "/api/v1/trash/organizations": payload = []
                route.fulfill(content_type="application/json", body=json.dumps(payload))

            with sync_playwright() as p:
                browser = p.chromium.launch(headless=True)
                page = browser.new_page()
                page.route("**/api/**", dispatch)
                page.goto(self.url + "/admin", wait_until="domcontentloaded")
                page.locator("body.authenticated").wait_for()
                page.wait_for_timeout(250)
                page.evaluate("""() => { window.roleMutations=[]; const node=document.querySelector('#accountName'); new MutationObserver(() => roleMutations.push(node.textContent)).observe(node,{childList:true,characterData:true,subtree:true}); }""")
                calls.clear()
                for view in ("settings", "overview", "settings"):
                    page.locator(f'.nav [data-view="{view}"]').click()
                    page.wait_for_timeout(80)
                self.assertFalse(any("my-role-summary" in call for call in calls))
                self.assertFalse(page.evaluate("roleMutations.some(value => value === 'tester')"))
                self.assertEqual(page.locator("#accountName").text_content(), "tester · 管理员" if platform_admin else "tester · 组织管理员")
                page.evaluate("async () => await ManagementSettings.switchOrganization('b')")
                self.assertEqual(page.locator("#accountName").text_content(), "tester · 管理员" if platform_admin else "tester · 只读人员")
                if not platform_admin:
                    roles["b"] = "operator"
                    page.evaluate("async () => await ManagementSettings.refresh()")
                    self.assertEqual(page.locator("#accountName").text_content(), "tester · 运维人员")
                if platform_admin:
                    page.locator('.nav [data-view="platform"]').click()
                    page.wait_for_timeout(100)
                    self.assertFalse(page.locator('#globalOrganizationControl').is_visible())
                    page.locator('.nav [data-view="overview"]').click()
                    self.assertTrue(page.locator('#globalOrganizationControl').is_visible())
                    page.evaluate("const refreshBase=loadAll; loadAll=()=>window.refreshCompleted=refreshBase()")
                    page.locator('#accountMenu button[onclick="loadAll()"]').click()
                    self.assertTrue(page.evaluate('async () => await window.refreshCompleted'))
                    self.assertTrue(page.locator('#globalOrganizationControl').is_visible())
                    self.assertEqual(page.evaluate('ManagementSettings.state.organizationId'), 'b')
                browser.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
