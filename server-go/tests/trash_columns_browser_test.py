#!/usr/bin/env python3
"""Real-Chromium layout checks for the two recycle-bin tables."""
import json
import sys
import unittest
from pathlib import Path
from urllib.parse import urlparse

sys.path.insert(0, "server-go/tests")
import settings_runtime_browser_test as runtime
from playwright.sync_api import sync_playwright


class TrashColumnsBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        runtime.SettingsRuntimeBrowserTest.setUpClass()
        cls.url = runtime.SettingsRuntimeBrowserTest.base_url

    @classmethod
    def tearDownClass(cls):
        runtime.SettingsRuntimeBrowserTest.tearDownClass()

    def test_columns_match_at_desktop_viewports(self):
        tenant = [{"id": "tenant-trash", "name": "很长的部门名称用于确认名称列保留弹性空间", "kind": "department", "deletedAt": "2026-09-23T12:34:56Z"}]
        platform = [{"id": "platform-trash", "name": "很长的组织名称用于确认名称列保留弹性空间", "deletedAt": "2026-09-23T12:34:56Z"}]

        def dispatch(route):
            parsed, path = urlparse(route.request.url), urlparse(route.request.url).path
            payload = []
            if path == "/api/v1/auth/me": payload = {"username":"runtime-admin","role":"admin","platformAdmin":True}
            elif path == "/api/v1/auth/activity": payload = {}
            elif path in ("/api/v1/organization-directory", "/api/v1/organizations"): payload = [{"id":"org-a","name":"组织 A","state":"active"}]
            elif path == "/api/v1/trash/organizations": payload = platform
            elif path.endswith(("/departments", "/members", "/roles")) or path.startswith("/api/v1/ssh-identities"): payload = []
            elif path.endswith("/trash"): payload = tenant if parsed.query == "kind=department" else []
            route.fulfill(content_type="application/json", body=json.dumps(payload))

        def metrics(page, selector):
            return page.locator(selector).evaluate("""table => {
              const box=table.closest('.table-scroll'), head=[...table.querySelectorAll('thead th')], row=[...table.querySelectorAll('tbody tr:first-child td')];
              const rect=x=>x.getBoundingClientRect(), time=rect(head.at(-2)), action=rect(head.at(-1)), date=row.at(-2);
              return {overflow:box.scrollWidth>box.clientWidth, gap:Math.round(action.left-time.right), widths:[Math.round(time.width),Math.round(action.width)], aligned:head.every((h,i)=>Math.round(rect(h).left)===Math.round(rect(row[i]).left)), dateFits:date.scrollWidth<=date.clientWidth, buttons:[...row.at(-1).querySelectorAll('button')].map(x=>Math.round(rect(x).top))};
            }""")

        artifacts = Path("server-go/tests/artifacts-trash-columns")
        artifacts.mkdir(exist_ok=True)
        with sync_playwright() as p:
            browser = p.chromium.launch(headless=True)
            for width in (1580, 1280):
                page = browser.new_page(viewport={"width": width, "height": 900})
                page.set_default_timeout(5000); page.route("**/api/**", dispatch)
                page.goto(self.url + "/admin", wait_until="domcontentloaded"); page.locator("body.authenticated").wait_for()
                page.evaluate("async () => { selectView('settings'); await showSettingsTab('trash') }")
                page.locator("#managementTrashResult").wait_for(state="attached")
                tenant_metrics = metrics(page, ".management-trash .trash-table")
                page.screenshot(path=str(artifacts / f"tenant-{width}.png"), full_page=True)
                page.evaluate("async () => { await ManagementSettings.refresh(); selectView('platform'); await showSettingsTab('platformTrash') }")
                page.locator("#platformTrashResult").wait_for(state="attached")
                platform_metrics = metrics(page, ".trash-table")
                page.screenshot(path=str(artifacts / f"platform-{width}.png"), full_page=True)
                for value in (tenant_metrics, platform_metrics):
                    self.assertFalse(value["overflow"]); self.assertLessEqual(value["gap"], 1); self.assertTrue(value["aligned"]); self.assertTrue(value["dateFits"]); self.assertEqual(len(set(value["buttons"])), 1)
                self.assertEqual(tenant_metrics["widths"], platform_metrics["widths"])
                page.close()
            browser.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
