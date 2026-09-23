#!/usr/bin/env python3
"""Real-Chromium recycle-bin regression coverage for tenant and platform views."""
import json
import sys
import unittest
from urllib.parse import urlparse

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

    def test_recycle_bins_refresh_after_single_and_batch_actions(self):
        tenant, platform, calls = [], [], []

        def dispatcher(route):
            request = route.request
            parsed, method = urlparse(request.url), request.method
            path = parsed.path
            calls.append(f"{method} {path}")
            status, payload = 200, []
            if path == "/api/v1/auth/me":
                payload = {"username": "runtime-admin", "role": "admin", "platformAdmin": True}
            elif path == "/api/v1/auth/activity":
                payload = {}
            elif path in ("/api/v1/organization-directory", "/api/v1/organizations"):
                payload = [{"id": "org-a", "name": "组织 A", "state": "active"}]
            elif path == "/api/v1/trash/organizations":
                payload = platform
            elif path.endswith(("/departments", "/members", "/roles")) or path.startswith("/api/v1/ssh-identities"):
                payload = []
            elif path.endswith("/trash"):
                payload = tenant if parsed.query == "kind=department" else []
            elif method == "POST" and path.endswith("/restore"):
                item_id = path.split("/")[-2]
                if item_id.endswith("held"):
                    status, payload = 409, {"message": "受保留项"}
                else:
                    tenant[:] = [x for x in tenant if x["id"] != item_id]
                    platform[:] = [x for x in platform if x["id"] != item_id]
                    payload = {}
            elif method == "DELETE" and path.endswith("/purge"):
                item_id = path.split("/")[-2]
                if item_id.endswith("held"):
                    status, payload = 409, {"message": "受保留项"}
                else:
                    tenant[:] = [x for x in tenant if x["id"] != item_id]
                    platform[:] = [x for x in platform if x["id"] != item_id]
                    payload = {}
            route.fulfill(status=status, content_type="application/json", body=json.dumps(payload))

        with sync_playwright() as playwright:
            browser = playwright.chromium.launch(headless=True)
            page = browser.new_page()
            page.set_default_timeout(5000)
            page.route("**/api/**", dispatcher)
            page.goto(self.url + "/admin", wait_until="domcontentloaded")
            page.locator("body.authenticated").wait_for()
            page.wait_for_timeout(300)  # finish the production bootstrap before mutating fixtures
            page.evaluate("async () => { selectView('settings'); await showSettingsTab('trash') }")

            def tenant_view(items):
                tenant[:] = items
                page.evaluate("async () => { await ManagementSettings.refresh() }")
                page.locator("#managementTrashResult").wait_for(state="attached")

            def platform_view(items):
                platform[:] = items
                page.evaluate("async () => { await ManagementSettings.refresh(); selectView('platform'); await showSettingsTab('platformTrash') }")
                page.locator("#platformTrashResult").wait_for(state="attached")

            # Every group confirms live UI wiring, a completed refresh, and disabled batch controls.
            tenant_view([{"id":"tenant-restore","name":"Tenant restore","kind":"department","deletedAt":"2026-09-01"}])
            tenant_table = page.locator(".management-trash .platform-settings-table")
            self.assertEqual(tenant_table.locator("thead th").count(), 4)
            self.assertEqual(tenant_table.locator("thead th").all_text_contents(), ["", "部门名称", "删除时间", "操作"])
            self.assertEqual(tenant_table.locator("tbody tr").first.locator("td").count(), 4)
            self.assertTrue(tenant_table.evaluate("table => { const box=table.closest('.table-scroll'); return box.scrollWidth <= box.clientWidth }"))
            self.assertEqual(tenant_table.evaluate("table => [...table.querySelectorAll('thead th')].map((cell, i) => Math.round(cell.getBoundingClientRect().left) === Math.round(table.querySelectorAll('tbody tr:first-child td')[i].getBoundingClientRect().left))"), [True, True, True, True])
            page.locator('[data-trash-id][value="tenant-restore"]').locator("xpath=../../td[last()]").locator("button").first.click()
            page.locator('[data-trash-id][value="tenant-restore"]').wait_for(state="detached")
            self.assertTrue(page.locator("#managementBatchRestore").is_disabled())
            tenant_view([{"id":"tenant-purge","name":"Tenant purge","kind":"department","deletedAt":"2026-09-01"}])
            page.locator('[data-trash-id][value="tenant-purge"]').locator("xpath=../../td[last()]").locator("button").nth(1).click(); page.locator("#confirmAccept").click()
            page.locator('[data-trash-id][value="tenant-purge"]').wait_for(state="detached")
            self.assertTrue(page.locator("#managementBatchPurge").is_disabled())

            tenant_view([{"id":"tenant-batch-ok","name":"OK","kind":"department","deletedAt":"2026-09-01"},{"id":"tenant-batch-held","name":"Held","kind":"department","deletedAt":"2026-09-01"}])
            page.locator("[data-trash-all]").check(); page.locator("#managementBatchRestore").click()
            page.wait_for_function("() => document.querySelector('#managementTrashResult').textContent.includes('tenant-batch-held')")
            self.assertEqual(page.locator('[data-trash-id][value="tenant-batch-ok"]').count(), 0); self.assertEqual(page.locator('[data-trash-id][value="tenant-batch-held"]').count(), 1)
            self.assertTrue(page.locator("#managementBatchRestore").is_disabled())
            tenant_view([{"id":"tenant-purge-ok","name":"OK","kind":"department","deletedAt":"2026-09-01"},{"id":"tenant-purge-held","name":"Held","kind":"department","deletedAt":"2026-09-01"}])
            page.locator("[data-trash-all]").check(); page.locator("#managementBatchPurge").click(); page.locator("#confirmAccept").click()
            page.wait_for_function("() => document.querySelector('#managementTrashResult').textContent.includes('tenant-purge-held')")
            self.assertEqual(page.locator('[data-trash-id][value="tenant-purge-ok"]').count(), 0); self.assertEqual(page.locator('[data-trash-id][value="tenant-purge-held"]').count(), 1)
            self.assertTrue(page.locator("#managementBatchPurge").is_disabled())

            tenant_view([])
            tenant_table = page.locator(".management-trash .platform-settings-table")
            self.assertEqual(tenant_table.locator("thead th").count(), 4)
            self.assertEqual(tenant_table.locator("tbody .admin-empty-cell").get_attribute("colspan"), "4")
            self.assertTrue(tenant_table.evaluate("table => { const box=table.closest('.table-scroll'); return box.scrollWidth <= box.clientWidth }"))

            platform_view([{"id":"platform-restore","name":"Platform restore","deletedAt":"2026-09-01"}])
            page.locator('[data-platform-trash][value="platform-restore"]').locator("xpath=../../td[last()]").locator("button").first.click()
            page.locator('[data-platform-trash][value="platform-restore"]').wait_for(state="detached")
            self.assertTrue(page.locator("#platformBatchRestore").is_disabled())
            platform_view([{"id":"platform-purge","name":"Platform purge","deletedAt":"2026-09-01"}])
            page.locator('[data-platform-trash][value="platform-purge"]').locator("xpath=../../td[last()]").locator("button").nth(1).click(); page.locator("#confirmAccept").click()
            page.locator('[data-platform-trash][value="platform-purge"]').wait_for(state="detached")
            self.assertTrue(page.locator("#platformBatchPurge").is_disabled())

            platform_view([{"id":"platform-batch-ok","name":"OK","deletedAt":"2026-09-01"},{"id":"platform-batch-held","name":"Held","deletedAt":"2026-09-01"}])
            page.locator("[data-platform-trash-all]").check(); page.locator("#platformBatchRestore").click()
            page.wait_for_function("() => document.querySelector('#platformTrashResult').textContent.includes('platform-batch-held')")
            self.assertEqual(page.locator('[data-platform-trash][value="platform-batch-ok"]').count(), 0); self.assertEqual(page.locator('[data-platform-trash][value="platform-batch-held"]').count(), 1)
            self.assertTrue(page.locator("#platformBatchRestore").is_disabled())
            platform_view([{"id":"platform-purge-ok","name":"OK","deletedAt":"2026-09-01"},{"id":"platform-purge-held","name":"Held","deletedAt":"2026-09-01"}])
            page.locator("[data-platform-trash-all]").check(); page.locator("#platformBatchPurge").click(); page.locator("#confirmAccept").click()
            page.wait_for_function("() => document.querySelector('#platformTrashResult').textContent.includes('platform-purge-held')")
            self.assertEqual(page.locator('[data-platform-trash][value="platform-purge-ok"]').count(), 0); self.assertEqual(page.locator('[data-platform-trash][value="platform-purge-held"]').count(), 1)
            self.assertTrue(page.locator("#platformBatchPurge").is_disabled())
            browser.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
