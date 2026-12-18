#!/usr/bin/env python3
"""Independent Chromium/WebKit acceptance coverage for split platform settings.

It deliberately serves the production document: assertions cover the real
router, DOM listeners and dialogs, with a small in-process API fixture only.
"""
from __future__ import annotations

import json
import os
import sys
import threading
import unittest
from http import HTTPStatus
from http.server import ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlparse

from playwright.sync_api import sync_playwright

sys.path.insert(0, str(Path(__file__).resolve().parent))
from settings_runtime_browser_test import FixtureHandler, WEB

SCREENSHOTS = Path(__file__).resolve().parents[1] / "test-results" / "platform-split"


class PlatformFixture(FixtureHandler):
    """Adds split-platform data/routes without changing the shared fixture."""

    admin_posts: list[dict] = []
    bind_posts: list[dict] = []
    organization_posts: list[dict] = []
    deleted_admins: list[str] = []
    empty_directory = False
    gateway_connected = True
    organizations = [
        {"id": "org-empty", "name": "空组织", "state": "active"},
        {"id": "org-dept", "name": "有部门组织", "state": "active"},
    ]

    def send_json(self, value, status=HTTPStatus.OK):
        # Browsers may cancel a low-priority bootstrap request while a reload
        # begins; that is not an HTTP fixture failure worth printing as one.
        try:
            return super().send_json(value, status)
        except ConnectionAbortedError:
            return None

    def do_POST(self):  # noqa: N802
        path = urlparse(self.path).path
        length = int(self.headers.get("Content-Length", "0"))
        body = json.loads(self.rfile.read(length) or b"{}")
        if path == "/api/v1/platform-administrators":
            self.__class__.admin_posts.append(body)
            return self.send_json({"id": "created-platform-admin", **body})
        if path == "/api/v1/organizations":
            self.__class__.organization_posts.append(body)
            row={"id": "created-org", "state": "active", **body}
            self.__class__.organizations.append(row)
            return self.send_json(row)
        if path.endswith("/bind"):
            self.__class__.bind_posts.append(body)
            return self.send_json({})
        # Parent only needs a request body for the POST routes it implements.
        if path.endswith("/members/new-account"):
            self.__class__.new_members.append(body)
            return self.send_json({"userId": body["username"]})
        return self.send_json({})

    def do_GET(self):  # noqa: N802
        path = urlparse(self.path).path
        self.__class__.requests.append(self.path)
        if path in {"/api/v1/organizations", "/api/v1/organization-directory"}:
            if self.__class__.empty_directory:
                return self.send_json([])
            return self.send_json(self.__class__.organizations)
        if path == "/api/v1/gateways":
            return self.send_json([
                {"gatewayId": "pending-gw", "name": "待绑定网关", "connected": self.__class__.gateway_connected},
                {"gatewayId": "bound-gw", "name": "已绑定网关", "canteenId": "dept-org-dept", "connected": self.__class__.gateway_connected},
            ])
        if path == "/api/v1/gateways/pending":
            return self.send_json([{"gatewayId": "pending-gw", "name": "待绑定网关"}])
        if path == "/api/v1/platform-administrators":
            rows = [
                {"id": "platform-bootstrap", "username": "runtime-admin", "state": "active", "isProtected": True},
                {"id": "platform-other", "username": "platform-other", "state": "active"},
            ]
            rows = [row for row in rows if row["id"] not in self.__class__.deleted_admins]
            rows.extend({"id": "created-platform-admin", "username": x["username"], "state": "active"} for x in self.__class__.admin_posts)
            return self.send_json(rows)
        if path == "/api/v1/organizations/org-empty/departments":
            return self.send_json([])
        if path == "/api/v1/organizations/org-dept/departments":
            return self.send_json([{"id": "dept-org-dept", "name": "运维部", "state": "active"}])
        return super().do_GET()

    def do_DELETE(self):  # noqa: N802
        path = urlparse(self.path).path
        if path.startswith("/api/v1/platform-administrators/"):
            self.__class__.deleted_admins.append(path.rsplit("/", 1)[-1])
        if path.startswith("/api/v1/organizations/"):
            org_id=path.rsplit("/", 1)[-1]
            self.__class__.organizations=[row for row in self.__class__.organizations if row["id"]!=org_id]
        return self.send_json({})

    def do_PATCH(self):  # noqa: N802
        path = urlparse(self.path).path
        length = int(self.headers.get("Content-Length", "0"))
        body = json.loads(self.rfile.read(length) or b"{}")
        if path.startswith("/api/v1/platform-administrators/"):
            self.__class__.platform_patches.append(body)
        return self.send_json({})


class PlatformSplitAcceptanceTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        for name in ("requests", "identity_posts", "role_patches", "member_patches", "platform_patches", "deletes", "new_members"):
            setattr(PlatformFixture, name, [])
        PlatformFixture.admin_posts = []
        PlatformFixture.bind_posts = []
        PlatformFixture.organization_posts = []
        PlatformFixture.deleted_admins = []
        PlatformFixture.empty_directory = False
        PlatformFixture.gateway_connected = True
        PlatformFixture.organizations = [
            {"id": "org-empty", "name": "空组织", "state": "active"},
            {"id": "org-dept", "name": "有部门组织", "state": "active"},
        ]
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), PlatformFixture)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.base_url = f"http://127.0.0.1:{cls.server.server_port}"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.thread.join(timeout=5)

    def page(self, browser_name):
        browser = getattr(self.playwright, browser_name).launch(headless=True)
        page = browser.new_page(viewport={"width": 1280, "height": 900})
        page.set_default_timeout(8000)
        faults = []
        page.on("pageerror", lambda error: faults.append(f"pageerror: {error}"))
        page.on("console", lambda message: faults.append(f"console {message.type}: {message.text}") if message.type == "error" else None)
        # Native dialogs indicate a regression.  Do not dismiss or accept them.
        page.on("dialog", lambda dialog: faults.append(f"native {dialog.type}: {dialog.message}"))
        return browser, page, faults

    def assert_clean(self, faults):
        self.assertFalse(faults, "real browser failures:\n" + "\n".join(faults))

    def test_platform_and_tenant_split_in_chromium_and_webkit(self):
        with sync_playwright() as self.playwright:
            for engine in ("chromium", "webkit"):
                with self.subTest(engine=engine):
                    PlatformFixture.admin_posts = []
                    PlatformFixture.bind_posts = []
                    PlatformFixture.organization_posts = []
                    PlatformFixture.deleted_admins = []
                    PlatformFixture.platform_patches = []
                    browser, page, faults = self.page(engine)
                    try:
                        page.goto(self.base_url + "/admin", wait_until="domcontentloaded")
                        page.locator("body.authenticated").wait_for()
                        self.assertEqual(page.locator('.nav [data-view="settings"]').count(), 1)
                        self.assertEqual(page.locator('.nav [data-view="platform"]').count(), 1)
                        page.locator('.nav [data-view="settings"]').click()
                        page.locator('.settings-tabs [data-settings="organization"].active').wait_for()
                        self.assertEqual(page.locator('.settings-tabs [data-settings]').count(), 5)
                        for tab in ("organization", "members", "roles", "identities", "trash"):
                            page.locator(f'.settings-tabs [data-settings="{tab}"]').click()
                            page.locator(f'.settings-tabs [data-settings="{tab}"].active').wait_for()
                        tenant_text = page.locator("#organizationSection").inner_text()
                        self.assertNotIn("平台管理员", tenant_text)
                        self.assertNotIn("待绑定网关", tenant_text)
                        self.assertFalse(page.locator("[data-platform-new-org]").is_visible())

                        page.locator('.nav [data-view="platform"]').click()
                        page.locator('.settings-tabs [data-settings="platformOrganizations"].active').wait_for()
                        self.assertTrue(page.locator("#globalOrganizationControl").is_hidden())
                        self.assertEqual(page.locator('.settings-tabs [data-settings]').count(), 6)
                        self.assertTrue(page.locator("[data-platform-new-org]").is_visible())
                        for tab in ("platformOrganizations", "platformAdmins", "platformGateways", "platformTrash"):
                            page.locator(f'.settings-tabs [data-settings="{tab}"]').click()
                            page.locator(f'.settings-tabs [data-settings="{tab}"].active').wait_for()
                            self.assertTrue(page.url.endswith(f"#platform?tab={tab}"), f"click did not write platform tab route for {tab}: {page.url}")
                        page.locator('.settings-tabs [data-settings="platformGateways"]').click()
                        page.locator('[data-platform-bind="pending-gw"]').wait_for()

                        # Cross-navigation preserves each side's selected tab.
                        page.locator('.nav [data-view="settings"]').click()
                        page.locator('.settings-tabs [data-settings="roles"]').click()
                        page.locator('.settings-tabs [data-settings="roles"].active').wait_for()
                        if engine == "chromium":
                            SCREENSHOTS.mkdir(parents=True, exist_ok=True)
                            page.screenshot(path=str(SCREENSHOTS / "tenant-settings-roles.png"), full_page=True)
                        page.locator('.nav [data-view="platform"]').click()
                        page.locator('.settings-tabs [data-settings="platformGateways"].active').wait_for()
                        if engine == "chromium":
                            page.screenshot(path=str(SCREENSHOTS / "platform-settings-gateways.png"), full_page=True)
                        # Browser history, unlike app-local navigation, must
                        # restore the precise platform tab from its URL.
                        page.locator('.settings-tabs [data-settings="platformAdmins"]').click()
                        page.locator('.settings-tabs [data-settings="platformAdmins"].active').wait_for()
                        page.go_back(wait_until="domcontentloaded")
                        page.locator('.settings-tabs [data-settings="platformGateways"].active').wait_for()
                        page.go_forward(wait_until="domcontentloaded")
                        page.locator('.settings-tabs [data-settings="platformAdmins"].active').wait_for()
                        page.locator('.nav [data-view="settings"]').click()
                        page.locator('.settings-tabs [data-settings="roles"].active').wait_for()
                        page.locator('.nav [data-view="platform"]').click()
                        for tab in ("platformOrganizations", "platformAdmins", "platformGateways", "platformTrash"):
                            page.goto(self.base_url + f"/admin#platform?tab={tab}", wait_until="domcontentloaded")
                            page.reload(wait_until="domcontentloaded")
                            page.locator("body.authenticated").wait_for()
                            page.wait_for_timeout(300)
                            self.assertEqual(
                                page.locator('.settings-tabs .active').get_attribute("data-settings"), tab,
                                f"direct route lost: url={page.url}",
                            )
                            if tab == "platformOrganizations":
                                page.locator('[data-platform-org-edit="org-dept"]').wait_for()
                                self.assertEqual(page.locator('.platform-organization-card').count(), 2)
                                self.assertEqual(page.locator('.platform-organization-actions').first.evaluate('e => getComputedStyle(e).justifyContent'), 'flex-end')
                            elif tab == "platformGateways":
                                page.locator('[data-platform-bind="pending-gw"]').wait_for()
                            else:
                                first = page.locator('.platform-settings-table th').first
                                first.wait_for()
                                self.assertGreaterEqual(first.evaluate('e => parseFloat(getComputedStyle(e).paddingLeft)'), 20)
                                self.assertEqual(page.locator('.platform-settings-table th').last.evaluate('e => getComputedStyle(e).textAlign'), 'right')

                        # Platform organization operations remain available even
                        # before the tenant/global organization picker has a value.
                        page.goto(self.base_url + "/admin#platform?tab=platformOrganizations", wait_until="domcontentloaded")
                        page.reload(wait_until="domcontentloaded")
                        page.locator("body.authenticated").wait_for()
                        page.evaluate("ManagementSettings.state.organizationId='' ")
                        self.assertTrue(page.locator("[data-platform-new-org]").is_visible())
                        page.locator("[data-platform-new-org]").click()
                        page.locator("#managementDialog").wait_for()
                        self.assertEqual(page.locator("#managementDialogTitle").inner_text(), "新建组织")
                        page.locator("#managementDialogAccept").click()
                        self.assertTrue(page.locator("#managementDialog").is_visible(), "blank new-org submission must stay in the controlled dialog")
                        page.locator('button[onclick="ManagementSettings.closeDialog()"]').click()

                        # Binding an empty org then an org with a department must
                        # change only the dialog target, never the global selection.
                        page.locator('.settings-tabs [data-settings="platformGateways"]').click()
                        page.locator('[data-platform-bind="pending-gw"]').click()
                        global_before = page.evaluate("ManagementSettings.state.organizationId")
                        page.locator("#gatewayOrganization").select_option("org-empty")
                        self.assertEqual(page.locator("#gatewayCanteen option:not([value=''])").count(), 0)
                        self.assertTrue(page.locator("#gatewayBindDialog button[type=submit]").is_disabled())
                        page.locator("#gatewayOrganization").select_option("org-dept")
                        page.locator("#gatewayCanteen").select_option("dept-org-dept")
                        self.assertEqual(page.evaluate("ManagementSettings.state.organizationId"), global_before)
                        page.locator("#gatewayBindDialog button[type=button]").last.click()

                        # Edit and create both submit and refresh the platform list.
                        page.locator('.settings-tabs [data-settings="platformAdmins"]').click()
                        page.locator('[data-platform-admin-edit="platform-other"]').click()
                        page.locator('input[name="platformAdminStateChoice"][value="disabled"]').check()
                        page.locator("#managementDialogAccept").click()
                        page.locator("#managementDialog").wait_for(state="hidden")
                        self.assertTrue(PlatformFixture.platform_patches)
                        page.locator("[data-platform-new-admin]").click()
                        page.locator("#platformAdminUsername").fill("platform-created")
                        page.locator("#platformAdminPassword").fill("matching")
                        page.locator("#platformAdminPasswordConfirm").fill("matching")
                        page.locator("#managementDialogAccept").click()
                        page.locator("#managementDialog").wait_for(state="hidden")
                        self.assertTrue(PlatformFixture.admin_posts)
                        self.assertEqual(page.locator('.settings-tabs .active').get_attribute("data-settings"), "platformAdmins")
                        page.get_by_text("platform-created", exact=True).wait_for()
                        self.assertIn("platform-created", page.locator("#organizationSection").inner_text())
                        page.locator('[data-platform-admin-delete="platform-other"]').click()
                        page.locator("#managementDialogAccept").click()
                        page.locator("#managementDialog").wait_for(state="hidden")
                        page.locator('[data-platform-admin-delete="platform-other"]').wait_for(state="detached")
                        self.assertEqual(page.locator('[data-platform-admin-delete="platform-other"]').count(), 0)
                        self.assertEqual(page.locator('.settings-tabs .active').get_attribute("data-settings"), "platformAdmins")
                        self.assert_clean(faults)
                    finally:
                        browser.close()

    def test_non_platform_user_has_no_platform_navigation_or_deep_link(self):
        with sync_playwright() as self.playwright:
            browser, page, faults = self.page("chromium")
            try:
                page.route("**/api/v1/auth/me", lambda route: route.fulfill(json={"username": "org-admin", "role": "admin", "platformAdmin": False, "expiresAt": "2099-01-01T00:00:00Z"}))
                page.goto(self.base_url + "/admin#platform?tab=platformAdmins", wait_until="domcontentloaded")
                page.locator("body.authenticated").wait_for()
                self.assertTrue(page.locator('.nav [data-view="platform"]').is_hidden())
                self.assertEqual(page.locator('.nav [data-view="platform"]').count(), 1)
                self.assertNotIn("#platform", page.url)
                self.assertEqual(page.locator('.settings-tabs [data-settings="platformAdmins"]').count(), 0)
                self.assert_clean(faults)
            finally:
                browser.close()

    def test_gateway_card_poll_updates_only_while_platform_gateway_view_is_visible(self):
        with sync_playwright() as self.playwright:
            browser, page, faults = self.page("chromium")
            try:
                PlatformFixture.gateway_connected = True
                page.add_init_script("""
                    window.__platformGatewayIntervals=[];
                    const nativeSetInterval=window.setInterval;
                    window.setInterval=(callback,delay,...args)=>{
                        window.__platformGatewayIntervals.push({callback,delay,args});
                        return nativeSetInterval(callback,delay,...args);
                    };
                """)
                page.goto(self.base_url + "/admin#platform?tab=platformGateways", wait_until="domcontentloaded")
                page.locator("body.authenticated").wait_for()
                card = page.locator(".platform-gateway-access-grid .gateway-access-card").filter(has_text="已绑定网关")
                card.locator(".status-dot.online").wait_for()
                self.assertEqual(page.evaluate("window.__platformGatewayIntervals.filter(x=>x.delay===30000).length"), 1)

                PlatformFixture.gateway_connected = False
                page.evaluate("window.__platformGatewayIntervals.find(x=>x.delay===30000).callback(...window.__platformGatewayIntervals.find(x=>x.delay===30000).args)")
                card.locator(".status-dot:not(.online)").wait_for()

                page.locator('.nav [data-view="overview"]').click()
                before = sum(urlparse(path).path == "/api/v1/gateways" for path in PlatformFixture.requests)
                page.evaluate("window.__platformGatewayIntervals.find(x=>x.delay===30000).callback(...window.__platformGatewayIntervals.find(x=>x.delay===30000).args)")
                page.wait_for_timeout(100)
                after = sum(urlparse(path).path == "/api/v1/gateways" for path in PlatformFixture.requests)
                self.assertEqual(after, before, "gateway polling continued after leaving platform settings")

                page.locator('.nav [data-view="platform"]').click()
                page.locator('.settings-tabs [data-settings="platformGateways"].active').wait_for()
                card.locator(".status-dot:not(.online)").wait_for()
                self.assert_clean(faults)
            finally:
                PlatformFixture.gateway_connected = True
                browser.close()

    def test_platform_zero_organization_directory_keeps_platform_entry_available(self):
        PlatformFixture.empty_directory = True
        try:
            with sync_playwright() as self.playwright:
                browser, page, faults = self.page("chromium")
                try:
                    page.goto(self.base_url + "/admin#platform?tab=platformOrganizations", wait_until="domcontentloaded")
                    page.reload(wait_until="domcontentloaded")
                    page.locator("body.authenticated").wait_for()
                    page.locator('.settings-tabs [data-settings="platformOrganizations"].active').wait_for()
                    self.assertEqual(page.evaluate("ManagementSettings.state.organizations.length"), 0)
                    self.assertTrue(page.locator("[data-platform-new-org]").is_visible())
                    self.assert_clean(faults)
                finally:
                    browser.close()
        finally:
            PlatformFixture.empty_directory = False

    def test_platform_organization_crud_keeps_selector_hidden_and_refreshes_cards(self):
        with sync_playwright() as self.playwright:
            browser, page, faults = self.page("chromium")
            try:
                page.goto(self.base_url + "/admin#platform?tab=platformOrganizations", wait_until="domcontentloaded")
                page.locator("body.authenticated").wait_for()
                page.locator('[data-platform-new-org]').click()
                page.locator('#managementOrgName').fill('新组织')
                page.locator('#managementDialogAccept').click()
                page.locator('#managementDialog').wait_for(state='hidden')
                page.locator('[data-platform-org-edit="created-org"]').wait_for()
                self.assertTrue(page.locator('#globalOrganizationControl').is_hidden())
                page.locator('[data-platform-org-delete="created-org"]').click()
                page.locator('#platformDeleteOrganization').fill('新组织')
                page.locator('#managementDialogAccept').click()
                page.locator('#managementDialog').wait_for(state='hidden')
                self.assertEqual(page.locator('[data-platform-org-edit="created-org"]').count(), 0)
                self.assertTrue(page.locator('#globalOrganizationControl').is_hidden())
                page.locator('.nav [data-view="settings"]').click()
                page.locator('#globalOrganizationControl').wait_for(state='visible')
                self.assert_clean(faults)
            finally:
                browser.close()
