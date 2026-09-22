#!/usr/bin/env python3
"""Focused real-Chromium refresh coverage for both recycle-bin views."""
import sys
import unittest

sys.path.insert(0, "server-go/tests")
import settings_runtime_browser_test as runtime
from playwright.sync_api import sync_playwright


class TrashRefreshBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        runtime.SettingsRuntimeBrowserTest.setUpClass()
        cls.url = runtime.SettingsRuntimeBrowserTest.base_url

    @classmethod
    def tearDownClass(cls):
        runtime.SettingsRuntimeBrowserTest.tearDownClass()

    def test_tenant_and_platform_trash_refresh_after_success_and_partial_failure(self):
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            page = browser.new_page()
            page.set_default_timeout(5000)
            page.goto(self.url + "/admin", wait_until="domcontentloaded")
            page.locator("body.authenticated").wait_for()
            page.wait_for_timeout(700)  # let the production bootstrap settle
            page.evaluate("() => ManagementSettings.refresh()")
            page.evaluate("async () => { selectView('settings'); await showSettingsTab('trash') }")
            tenant_items = [{"id": "ok", "name": "OK", "kind": "department", "deletedAt": "2026-09-01"}, {"id": "held", "name": "Held", "kind": "department", "deletedAt": "2026-09-01"}]
            page.evaluate("items => { ManagementSettings.state.organizationId='org-a'; ManagementSettings.state.activeTab='trash'; ManagementSettings.state.trash=items; ManagementSettings.showTrash() }", tenant_items)
            page.route("**/trash/department/ok/restore", lambda route: route.fulfill(status=200, body="{}"))
            page.route("**/organizations/org-a/trash?kind=department", lambda route: route.fulfill(content_type="application/json", body='[{"id":"held","name":"Held","kind":"department","deletedAt":"2026-09-01"}]'))
            page.evaluate("() => ManagementSettings.restoreTrash('department','ok')")
            page.wait_for_timeout(250)
            self.assertEqual(page.locator('[data-trash-id][value="held"]').count(), 1)
            self.assertEqual(page.locator('[data-trash-id][value="ok"]').count(), 0)
            self.assertTrue(page.locator('#managementBatchRestore').is_disabled())

            page.route("**/trash/department/held/restore", lambda route: route.fulfill(status=409, body="held"))
            page.evaluate("() => ManagementSettings.restoreTrash('department','held')")
            page.wait_for_timeout(100)
            self.assertEqual(page.locator('[data-trash-id][value="held"]').count(), 1, "failed item must remain")
            page.evaluate("() => { ManagementSettings.state.trash=[{id:'purge-ok',name:'Purge OK',kind:'department',deletedAt:'2026-09-01'}]; ManagementSettings.showTrash() }")
            page.route("**/trash/department/purge-ok/purge", lambda route: route.fulfill(status=200, body="{}"))
            page.evaluate("() => { void ManagementSettings.purgeTrash('department','purge-ok','Purge OK') }")
            page.wait_for_timeout(50)
            dialogs = page.evaluate("() => [...document.querySelectorAll('dialog')].map(d=>({id:d.id,open:d.open,display:getComputedStyle(d).display,visible:!!(d.offsetWidth||d.offsetHeight)}))")
            print("purge dialogs", dialogs, flush=True)
            self.assertTrue(any(d["open"] for d in dialogs), dialogs)
            page.locator('#confirmAccept').click()


            platform_items = [{"id": "org-ok", "name": "Org OK", "deletedAt": "2026-09-01"}, {"id": "org-held", "name": "Org Held", "deletedAt": "2026-09-01"}]
            page.evaluate("async items => { ManagementSettings.state.organizationTrash=items; selectView('platform'); await showSettingsTab('platformTrash') }", platform_items)
            page.route("**/organizations/org-ok/restore", lambda route: route.fulfill(status=200, body="{}"))
            page.route("**/organizations/org-held/restore", lambda route: route.fulfill(status=409, body="held"))
            page.route("**/trash/organizations", lambda route: route.fulfill(content_type="application/json", body='[{"id":"org-held","name":"Org Held","deletedAt":"2026-09-01"}]'))
            page.locator('[data-platform-trash-all]').check()
            page.locator('#platformBatchRestore').click()
            page.wait_for_timeout(250)
            self.assertEqual(page.locator('[data-platform-trash][value="org-held"]').count(), 1)
            self.assertEqual(page.locator('[data-platform-trash][value="org-ok"]').count(), 0)
            self.assertIn("已恢复 1/1", page.locator('#platformTrashResult').inner_text())
            self.assertTrue(page.locator('#platformBatchRestore').is_disabled())

            browser.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
