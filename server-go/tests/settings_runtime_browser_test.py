#!/usr/bin/env python3
"""Browser-level regression coverage for the real admin settings document.

This serves the production HTML and companion assets over HTTP, then drives it
with Playwright.  API responses are deliberately small fixture data; DOM APIs,
event handlers, routing, and the page's actual scripts run in a real browser.
"""
from __future__ import annotations

import json
import os
import threading
import time
import unittest
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

from playwright.sync_api import sync_playwright


WEB = Path(__file__).resolve().parents[1] / "web"


class FixtureHandler(BaseHTTPRequestHandler):
    organizations_reads = 0
    requests: list[str] = []
    identity_posts: list[dict[str, object]] = []
    role_patches: list[dict[str, object]] = []
    member_patches: list[dict[str, object]] = []
    platform_patches: list[dict[str, object]] = []
    deletes: list[str] = []
    new_members: list[dict[str, object]] = []
    password_resets: list[str] = []
    delay_member_response = False

    def log_message(self, _format: str, *_args: object) -> None:
        pass

    def send_json(self, value: object, status: int = HTTPStatus.OK) -> None:
        data = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self) -> None:  # noqa: N802
        path = urlparse(self.path).path
        if path.endswith("/password"):
            FixtureHandler.password_resets.append(path)
            return self.send_json({})
        if path.endswith("/members/new-account"):
            length = int(self.headers.get("Content-Length", "0"))
            body = json.loads(self.rfile.read(length))
            FixtureHandler.new_members.append(body)
            return self.send_json({"userId": body["username"]})
        if self.path == "/api/v1/auth/login":
            return self.send_json({"username": "runtime-admin", "role": "admin", "platformAdmin": True, "expiresAt": "2099-01-01T00:00:00Z"})
        if self.path == "/api/v1/auth/activity":
            return self.send_json({"expiresAt": "2099-01-01T00:00:00Z"})
        if self.path == "/api/v1/ssh-identities":
            length = int(self.headers.get("Content-Length", "0"))
            FixtureHandler.identity_posts.append(json.loads(self.rfile.read(length)))
            return self.send_json({"id": "fixture-identity", "name": "fixture", "username": "root", "authType": "password"})
        self.send_json({})

    def do_PATCH(self) -> None:  # noqa: N802
        path = urlparse(self.path).path
        length = int(self.headers.get("Content-Length", "0"))
        body = json.loads(self.rfile.read(length) or b"{}")
        if "/members/" in path:
            FixtureHandler.member_patches.append(body)
            user_id = path.rsplit("/", 1)[-1]
            for member in FixtureHandler.new_members:
                if member.get("username") == user_id:
                    member["state"] = body.get("state", "active")
            return self.send_json({})
        if path.startswith("/api/v1/platform-administrators/"):
            FixtureHandler.platform_patches.append(body)
            return self.send_json({})
        if "/roles/" in urlparse(self.path).path:
            FixtureHandler.role_patches.append(body)
            return self.send_json({"id": "editable-org-a"})
        self.send_json({})

    def do_DELETE(self) -> None:  # noqa: N802
        FixtureHandler.deletes.append(urlparse(self.path).path)
        self.send_json({})

    def do_GET(self) -> None:  # noqa: N802
        parsed = urlparse(self.path)
        path = parsed.path
        FixtureHandler.requests.append(self.path)
        if path in {"/admin", "/admin.html"}:
            return self.send_file(WEB / "admin.html", "text/html; charset=utf-8")
        if path in {"/auth.js", "/time.js", "/select-ui.js", "/host-trust.js", "/scrollbars.css", "/select-ui.css", "/admin-ui.css", "/network-details.css", "/device-share.js", "/headscale.js", "/headscale-clients.js", "/headscale-lan.js", "/headscale-derp.js"}:
            return self.send_file(WEB / path.lstrip("/"), "text/javascript" if path.endswith(".js") else "text/css")
        if path == "/api/v1/auth/me":
            return self.send_json({"username": "runtime-admin", "role": "admin", "platformAdmin": True, "expiresAt": "2099-01-01T00:00:00Z"})
        if path in {"/api/v1/organizations", "/api/v1/organization-directory"}:
            FixtureHandler.organizations_reads += 1
            # The first bootstrap response has exactly one organization. Later
            # refreshes expose a second one so the same browser exercise checks
            # automatic selection and an actual organization switch.
            orgs = [{"id": "org-a", "name": "运行时组织 A", "state": "active"}]
            if FixtureHandler.organizations_reads > 1:
                orgs.append({"id": "org-b", "name": "运行时组织 B", "state": "active"})
            return self.send_json(orgs)
        if path == "/api/v1/trash/organizations":
            return self.send_json([{"id": "deleted-org", "name": "已删除组织", "organizationName": "平台级", "deletedAt": "2026-09-01T00:00:00Z"}])
        if path == "/api/v1/platform-administrators":
            return self.send_json([{"id": "platform-bootstrap", "username": "runtime-admin", "displayName": "运行时平台管理员", "state": "active", "isProtected": True}, {"id": "platform-other", "username": "platform-other", "displayName": "第二平台管理员", "state": "active", "isProtected": False}])
        if path == "/api/v1/ssh-identities":
            return self.send_json([
                {"id": "identity-short", "name": "跳板机", "username": "root", "authType": "password", "state": "active"},
                {"id": "identity-long", "name": "非常长的 SSH 身份名称用于验证卡片不会拉宽布局", "username": "automation-service", "authType": "private_key", "state": "disabled"},
            ])
        if path in {"/api/v1/schools", "/api/v1/canteens", "/api/v1/gateways", "/api/v1/devices", "/api/v1/gateways/pending", "/api/v1/audits"}:
            return self.send_json([])
        if path.startswith("/api/v1/organizations/"):
            org = path.split("/")[4]
            if path.endswith("/departments"):
                name = "运行时组织 B" if org == "org-b" else f"部门 {org}"
                return self.send_json([{"id": f"dept-{org}", "name": name, "state": "active"}])
            if path.endswith("/members"):
                if FixtureHandler.delay_member_response:
                    time.sleep(0.35)
                rows=[{"userId": "runtime-admin", "username": "runtime-admin", "displayName": "运行时管理员", "departmentId": f"dept-{org}", "departmentName": f"部门 {org}", "roles": [{"id": f"role-{org}", "name": "管理员", "systemKey": "org_admin"}], "state": "active"}, {"userId": "runtime-operator", "username": "runtime-operator", "displayName": "运行时运维员", "departmentId": f"dept-{org}", "departmentName": f"部门 {org}", "roles": [{"id": f"editable-{org}", "name": "运行时角色"}], "state": "disabled"}]
                rows += [{"userId": x["username"], "username": x["username"], "displayName": x["displayName"], "departmentId": x["departmentId"], "departmentName": f"部门 {org}", "roles": [{"id": role_id, "name": "运行时角色"} for role_id in x["roleIds"]], "state": x.get("state", "active")} for x in FixtureHandler.new_members]
                return self.send_json(rows)
            if path.endswith("/roles"):
                return self.send_json([{"id": f"role-{org}", "name": "管理员", "systemKey": "org_admin", "permissions": [{"action": "gateway.read", "scope": "organization"}]}, {"id": f"editable-{org}", "name": "运行时角色", "defaultScope": "subtree", "scopeOverrides": ["gateway.read"], "permissions": [{"action": "gateway.read", "scope": "organization"}, {"action": "legacy.export", "scope": "custom_scope"}]}])
            if path.endswith("/trash"):
                return self.send_json([])
        self.send_json([], HTTPStatus.OK)

    def send_file(self, path: Path, content_type: str) -> None:
        if not path.is_file():
            self.send_error(HTTPStatus.NOT_FOUND)
            return
        data = path.read_bytes()
        self.send_response(HTTPStatus.OK)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


class SettingsRuntimeBrowserTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        FixtureHandler.organizations_reads = 0
        FixtureHandler.requests = []
        FixtureHandler.identity_posts = []
        FixtureHandler.role_patches = []
        FixtureHandler.member_patches = []
        FixtureHandler.platform_patches = []
        FixtureHandler.deletes = []
        FixtureHandler.new_members = []
        FixtureHandler.password_resets = []
        FixtureHandler.delay_member_response = False
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), FixtureHandler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        cls.base_url = f"http://127.0.0.1:{cls.server.server_port}"

    @classmethod
    def tearDownClass(cls) -> None:
        cls.server.shutdown()
        cls.thread.join(timeout=5)

    def test_platform_settings_runtime_flow(self) -> None:
        with sync_playwright() as playwright:
            browser = getattr(playwright, os.environ.get("PLAYWRIGHT_BROWSER", "chromium")).launch(headless=True)
            page = browser.new_page(viewport={"width": 1024, "height": 900})
            page.set_default_timeout(8000)
            errors: list[str] = []
            page.on("pageerror", lambda error: errors.append(f"pageerror: {error}\n{getattr(error, 'stack', '')}"))
            page.on("console", lambda message: errors.append(f"console {message.type}: {message.text}") if message.type == "error" else None)
            page.goto(self.base_url + "/admin", wait_until="domcontentloaded")
            # The fixture returns an authenticated /auth/me response, exercising
            # the same silent bootstrap path used by an existing session.
            page.locator("body.authenticated").wait_for()
            page.locator('.nav [data-view="settings"]').click()
            page.wait_for_timeout(500)
            # Management settings remain organization-scoped even for a
            # platform administrator.  Every tenant tab is truly navigable.
            self.assertFalse(page.locator("#globalOrganizationControl").is_hidden())
            self.assertTrue(page.locator('.nav [data-view="gateways"]').is_hidden())
            self.assertEqual(page.locator('.settings-tabs [data-settings]').count(), 5)
            for tab in ("organization", "members", "roles", "identities", "trash"):
                page.locator(f'.settings-tabs [data-settings="{tab}"]').click()
                page.locator(f'.settings-tabs [data-settings="{tab}"].active').wait_for()
                self.assertTrue(page.locator('.management-refactor').is_visible())
            self.assertTrue(page.locator('.nav [data-view="platform"]').is_visible())
            page.locator('.nav [data-view="platform"]').click()
            page.locator('.settings-tabs [data-settings="platformOrganizations"].active').wait_for()
            self.assertTrue(page.locator("#globalOrganizationControl").is_hidden())
            self.assertEqual(page.locator('.settings-tabs [data-settings]').count(), 5)
            self.assertTrue(page.locator('[data-platform-new-org]').is_visible())
            for tab, title in (("platformAdmins", "平台管理员"), ("platformGateways", "网关管理"), ("platformTrash", "平台回收站")):
                page.locator(f'.settings-tabs [data-settings="{tab}"]').click()
                page.locator(f'.settings-tabs [data-settings="{tab}"].active').wait_for()
                self.assertTrue(page.locator('.management-refactor').is_visible())
                self.assertTrue(page.locator('.management-refactor').inner_text().strip())
            page.locator('.nav [data-view="overview"]').click()
            page.locator('.nav [data-view="platform"]').click()
            page.locator('.settings-tabs [data-settings="platformTrash"].active').wait_for()
            screenshot_dir = os.environ.get("SETTINGS_UI_SCREENSHOT_DIR")
            if screenshot_dir:
                os.makedirs(screenshot_dir, exist_ok=True)
                page.set_viewport_size({"width": 1440, "height": 900})
                page.screenshot(path=os.path.join(screenshot_dir, "platform-settings-1440x900.png"), full_page=True)
            page.locator('.nav [data-view="settings"]').click()
            page.locator('.settings-tabs [data-settings="trash"].active').wait_for()
            self.assertFalse(page.locator("#globalOrganizationControl").is_hidden())
            if screenshot_dir:
                page.screenshot(path=os.path.join(screenshot_dir, "organization-settings-1440x900.png"), full_page=True)
            self.assertFalse(errors, "real browser emitted errors:\n" + "\n".join(errors))
            self.assertGreater(page.locator(".management-refactor").count(), 0, "settings renderer failed to attach; errors=" + repr(errors) + "; active=" + str(page.locator(".nav .active").get_attribute("data-view")))
            self.assertTrue(page.locator(".management-refactor").is_visible(), "settings renderer attached a hidden panel: " + page.locator("#organizationSection").get_attribute("class"))
            self.assertEqual(page.locator("#globalOrganizationControl select").input_value(), "org-a", "the global account picker selects the bootstrap organization")
            self.assertEqual(page.locator(".management-org-picker select").count(), 0, "settings must not retain a local organization picker")
            new_org = page.locator(".management-sidebar-head button", has_text="新建组织")
            self.assertEqual(new_org.count(), 0, "tenant settings must not expose platform organization creation")
            page.locator("#globalOrganizationControl").wait_for()
            # Capture the two non-management select edge cases in the actual
            # browser document: no saved SSH identity and the HTTP default.
            screenshot_dir = os.environ.get("SETTINGS_UI_SCREENSHOT_DIR")
            if screenshot_dir:
                os.makedirs(screenshot_dir, exist_ok=True)
                page.evaluate("""() => {
                    const dialog = document.querySelector('#sshSettingsDialog');
                    const select = document.querySelector('#sshIdentity');
                    const saved = sshIdentities; sshIdentities = [];
                    select.innerHTML = identityOptions(); sshIdentities = saved;
                    dialog.showModal(); window.SelectUI.refresh(select).show();
                }""")
                page.screenshot(path=os.path.join(screenshot_dir, "ssh-identity-empty-dropdown.png"), full_page=True)
                page.evaluate("document.querySelector('#sshSettingsDialog').close()")
                page.evaluate("document.querySelector('#temporaryAccessDialog').showModal()")
                page.locator("#temporaryProtocol + .select-ui").click()
                self.assertEqual(page.locator("#temporaryProtocol").input_value(), "http")
                self.assertEqual(page.locator("#temporaryPort").input_value(), "80")
                page.screenshot(path=os.path.join(screenshot_dir, "temporary-http-protocol-dropdown.png"), full_page=True)
                page.evaluate("document.querySelector('#temporaryAccessDialog').close()")
                # The selected organization remains the trigger label, while
                # its menu is made of real organizations only.
                page.locator("#globalOrganizationControl .select-ui").click()
                org_list = page.locator(".select-ui-list:not([hidden])")
                self.assertNotIn("请选择", org_list.inner_text())
                self.assertGreaterEqual(org_list.locator("button").count(), 1)
                page.screenshot(path=os.path.join(screenshot_dir, "organization-current-menu.png"), full_page=True)
                page.locator("#globalOrganizationControl .select-ui").click()
                # The empty identity state is a single disabled explanatory
                # row, not an option the operator can select.
                page.evaluate("""() => {
                    const dialog = document.querySelector('#sshSettingsDialog');
                    const select = document.querySelector('#sshIdentity');
                    const saved = sshIdentities; sshIdentities = [];
                    select.innerHTML = identityOptions(); sshIdentities = saved;
                    dialog.showModal(); window.SelectUI.refresh(select).show();
                }""")
                identity_list = page.locator(".select-ui-list:not([hidden])")
                self.assertEqual(identity_list.locator("button").count(), 1)
                self.assertEqual(identity_list.locator("button").first.inner_text(), "暂无可用身份")
                self.assertTrue(identity_list.locator("button").first.is_disabled())
                page.evaluate("document.querySelector('#sshSettingsDialog').close()")
            # A SelectUI list inside the transformed, scrollable dialog must
            # use its trigger's viewport geometry, not the name field above it.
            def assert_modal_select(select_id: str, screenshot_name: str) -> None:
                trigger = page.locator(f"#{select_id} + .select-ui")
                trigger.click()
                popup = page.locator(".select-ui-list:not([hidden])")
                popup.wait_for()
                trigger_box, popup_box = trigger.bounding_box(), popup.bounding_box()
                name_box = page.locator("#managementDialog input").first.bounding_box()
                self.assertIsNotNone(trigger_box)
                self.assertIsNotNone(popup_box)
                self.assertIsNotNone(name_box)
                gap = popup_box["y"] - (trigger_box["y"] + trigger_box["height"]) if popup_box["y"] >= trigger_box["y"] else trigger_box["y"] - (popup_box["y"] + popup_box["height"])
                details = page.evaluate("() => { const list=document.querySelector('.select-ui-list:not([hidden])'), parent=list.offsetParent; return {parent:parent?.tagName, parentRect:parent?.getBoundingClientRect().toJSON(), dialog:document.querySelector('#managementDialog').getBoundingClientRect().toJSON(), top:list.style.top}; }")
                self.assertLessEqual(gap, 8, f"{select_id} popup is detached from its trigger: {gap}; trigger={trigger_box}; popup={popup_box}; placement={details}")
                overlaps_name = popup_box["x"] < name_box["x"] + name_box["width"] and popup_box["x"] + popup_box["width"] > name_box["x"] and popup_box["y"] < name_box["y"] + name_box["height"] and popup_box["y"] + popup_box["height"] > name_box["y"]
                self.assertFalse(overlaps_name, f"{select_id} popup covers the name input")
                if os.environ.get("SETTINGS_UI_SCREENSHOT_DIR"):
                    page.screenshot(path=os.path.join(os.environ["SETTINGS_UI_SCREENSHOT_DIR"], screenshot_name), full_page=True)

            page.set_viewport_size({"width": 1440, "height": 1000})
            page.evaluate("ManagementSettings.openOrganizationForm()")
            self.assertEqual(page.locator('input[name="managementOrgStateChoice"]').count(), 2)
            self.assertEqual(page.locator('input[name="managementOrgStateChoice"]:checked').input_value(), "active")
            page.set_viewport_size({"width": 768, "height": 1024})
            segment = page.locator(".status-segment")
            self.assertGreaterEqual(segment.bounding_box()["width"], 100)
            self.assertEqual(segment.locator("label").count(), 2)
            self.assertLessEqual(segment.bounding_box()["x"] + segment.bounding_box()["width"], 768)
            if os.environ.get("SETTINGS_UI_SCREENSHOT_DIR"):
                page.screenshot(path=os.path.join(os.environ["SETTINGS_UI_SCREENSHOT_DIR"], "editorg-status-segment-tablet.png"), full_page=True)
            page.evaluate("ManagementSettings.closeDialog()")
            page.evaluate("ManagementSettings.openDepartmentForm('dept-org-a')")
            assert_modal_select("managementDeptParent", "editdept-dropdown.png")
            parent_list = page.locator(".select-ui-list:not([hidden])")
            parent_option = parent_list.get_by_role("option", name="无上级（顶级部门）")
            self.assertEqual(parent_option.count(), 1)
            self.assertFalse(parent_option.is_disabled(), "top-level is a real empty domain value")
            page.locator("#managementDialog .modal-body").evaluate("node => { node.scrollTop = node.scrollHeight; node.dispatchEvent(new Event('scroll', {bubbles:true})); }")
            page.locator("#managementDeptParent + .select-ui").click()
            assert_modal_select("managementDeptParent", "editdept-dropdown-scroll.png")
            page.evaluate("ManagementSettings.closeDialog()")
            page.set_viewport_size({"width": 1024, "height": 900})
            page.locator('.settings-tabs [data-settings="organization"]').click()
            page.locator('[data-department="dept-org-a"]').wait_for()
            page.locator('[data-department="dept-org-a"]').click()
            self.assertEqual(page.locator('[data-department="dept-org-a"]').get_attribute("aria-current"), "page")
            self.assertEqual(page.locator(".management-refactor h3").inner_text(), "部门详情 · 部门 org-a")
            capture_dir = os.environ.get("SETTINGS_UI_SCREENSHOT_DIR")
            if capture_dir:
                os.makedirs(capture_dir, exist_ok=True)
                page.set_viewport_size({"width": 1440, "height": 1000})
                page.screenshot(path=os.path.join(capture_dir, "organization-tree-desktop.png"), full_page=True)
                page.set_viewport_size({"width": 768, "height": 1024})
                page.screenshot(path=os.path.join(capture_dir, "organization-tree-tablet.png"), full_page=True)
                page.set_viewport_size({"width": 1024, "height": 900})
            page.locator(".management-tree button", has_text="组织概览").click()
            self.assertEqual(page.locator(".management-tree button", has_text="组织概览").get_attribute("aria-current"), "page")
            self.assertEqual("组织概览", page.locator(".management-refactor h3").inner_text())
            self.assertIn("运行时组织 A", page.locator(".global-organization-control").inner_text())

            # Returning to the organization tab must keep the already loaded
            # tree, counts and valid department selection on every mutation and
            # animation frame while its background refresh is in flight.
            page.locator('[data-department="dept-org-a"]').click()
            page.evaluate("""() => {
                const root = document.querySelector('#organizationSection'), frames = [];
                const sample = () => {
                    const mount = root.querySelector('.management-refactor');
                    if (mount?.querySelector('h3')?.textContent?.includes('部门详情 · 部门 org-a')) frames.push({
                        tree: !!mount.querySelector('[data-department="dept-org-a"]'),
                        selected: mount.querySelector('[data-department="dept-org-a"]')?.getAttribute('aria-current') === 'page',
                        detail: mount.querySelector('h3')?.textContent === '部门详情 · 部门 org-a'
                    });
                };
                const observer = new MutationObserver(sample);
                observer.observe(root, {childList: true, subtree: true});
                let raf; const loop = () => { sample(); raf = requestAnimationFrame(loop); }; loop();
                window.__organizationSnapshotProbe = () => { observer.disconnect(); cancelAnimationFrame(raf); return frames; };
            }""")
            page.locator('.nav [data-view="overview"]').click()
            page.locator('.nav [data-view="overview"]').click()
            page.locator('.nav [data-view="settings"]').click()
            page.locator('[data-department="dept-org-a"]').wait_for()
            page.wait_for_timeout(120)
            snapshots = page.evaluate("window.__organizationSnapshotProbe()")
            self.assertTrue(snapshots and all(item["tree"] and item["selected"] and item["detail"] for item in snapshots), f"organization refresh flashed an incomplete department detail: {snapshots}")

            expected = {
                "organization": "组织概览",
                "members": "组织成员",
                "roles": "角色与权限",
                "identities": "SSH 身份库",
                "trash": "回收站",
            }
            for tab, unique_text in expected.items():
                page.locator(f'.settings-tabs [data-settings="{tab}"]').click()
                page.locator('.settings-tabs [data-settings="%s"]' % tab).wait_for()
                self.assertEqual(page.locator(".settings-tabs .active").get_attribute("data-settings"), tab)
                self.assertTrue(page.locator(".management-refactor").inner_text().find(unique_text) >= 0, f"{tab} did not render its unique content")

            # A selected non-organization tab must be chosen before settings
            # becomes visible again. Watch both DOM insertions and animation
            # frames so this rejects a transient organization mount, not just
            # an eventually-correct final DOM.
            for index, tab in enumerate(("members", "roles", "identities", "trash")):
                page.locator(f'.settings-tabs [data-settings="{tab}"]').click()
                page.locator(f'.settings-tabs [data-settings="{tab}"].active').wait_for()
                page.evaluate("""() => {
                    const root = document.querySelector('#organizationSection');
                    const flashes = [];
                    const record = node => {
                        if (node.nodeType !== Node.ELEMENT_NODE) return;
                        const title = node.matches?.('.management-refactor h3') ? node : node.querySelector?.('.management-refactor h3, h3');
                        if (title?.textContent?.includes('组织概览')) flashes.push(title.textContent.trim());
                    };
                    const observer = new MutationObserver(records => records.forEach(change => change.addedNodes.forEach(record)));
                    observer.observe(root, {childList: true, subtree: true});
                    let frame;
                    const sample = () => {
                        const title = root.querySelector('.management-refactor h3');
                        if (title?.textContent?.includes('组织概览')) flashes.push('frame:' + title.textContent.trim());
                        frame = requestAnimationFrame(sample);
                    };
                    frame = requestAnimationFrame(sample);
                    window.__settingsFlashProbe = () => { observer.disconnect(); cancelAnimationFrame(frame); return flashes; };
                }""")
                page.locator('.nav [data-view="overview"]').click()
                page.locator('.nav [data-view="settings"]').click()
                page.locator(f'.settings-tabs [data-settings="{tab}"].active').wait_for()
                page.wait_for_timeout(120)
                self.assertEqual(page.evaluate("window.__settingsFlashProbe()"), [], f"{tab} briefly mounted the organization panel")

            # A late members response must not replace the role tab selected
            # after that request began.
            FixtureHandler.delay_member_response = True
            page.locator('.settings-tabs [data-settings="members"]').click()
            page.locator('.settings-tabs [data-settings="roles"]').click()
            page.locator('.management-role-summary').first.wait_for()
            page.wait_for_timeout(500)
            self.assertEqual(page.locator('.settings-tabs .active').get_attribute("data-settings"), "roles")
            self.assertGreater(page.locator('.management-role-summary').count(), 0, "late members response replaced the selected role tab")
            FixtureHandler.delay_member_response = False

            # Account actions use data-bound IDs, so quotes in account IDs
            # cannot corrupt an inline handler. Editing keeps assignment data;
            # organization removal only calls the membership endpoint.
            page.locator('.settings-tabs [data-settings="members"]').click()
            page.locator('.account-members-card').wait_for()
            self.assertIn("runtime-operator", page.locator('.account-members-card').inner_text())
            page.locator('[data-member-edit="runtime-operator"]').click()
            page.locator('#managementDialog').wait_for()
            self.assertTrue(page.locator('#managementDialog input[disabled]').first.input_value())
            self.assertEqual(page.locator('#managementMemberDepartment').input_value(), 'dept-org-a')
            page.locator('input[name="managementMemberStateChoice"][value="active"]').check()
            page.locator('#managementDialogAccept').click()
            page.locator('#managementDialog').wait_for(state='hidden')
            self.assertEqual(FixtureHandler.member_patches[-1]['state'], 'active')
            page.locator('[data-member-remove="runtime-operator"]').click()
            self.assertEqual(page.locator('#managementDialogTitle').inner_text(), '删除组织成员')
            page.locator('#managementDialogAccept').click()
            page.locator('#managementDialog').wait_for(state='hidden')
            self.assertIn('/api/v1/organizations/org-a/members/runtime-operator', FixtureHandler.deletes)

            page.locator('[data-member-create]').click()
            page.locator('#managementAccountName').fill('mismatch-member')
            page.locator('#managementAccountPassword').fill('first')
            page.locator('#managementAccountPasswordConfirm').fill('second')
            new_count = len(FixtureHandler.new_members)
            page.locator('#managementDialogAccept').click()
            self.assertEqual(len(FixtureHandler.new_members), new_count, 'member password mismatch must not send POST')
            self.assertIn('两次输入的密码不一致', page.locator('#managementDialog').inner_text())
            page.locator('#managementDialog button[onclick="ManagementSettings.closeDialog()"]').click()
            page.locator('[data-member-create]').click()
            page.locator('#managementAccountName').fill('new-member')
            page.locator('#managementAccountPassword').fill('fixture-password')
            page.locator('#managementAccountPasswordConfirm').fill('fixture-password')
            page.locator('#managementMemberDepartment').select_option('dept-org-a')
            page.locator('[data-member-role]').last.check()
            page.locator('#managementDialogAccept').click()
            page.locator('#managementDialog').wait_for(state='hidden')
            self.assertEqual(FixtureHandler.new_members[-1]['displayName'], 'new-member')
            page.locator('[data-member-edit="new-member"]').click()
            self.assertEqual(page.locator('#managementDialog input[disabled]').first.input_value(), 'new-member')
            page.locator('input[name="managementMemberStateChoice"][value="disabled"]').check()
            page.locator('#managementDialogAccept').click()
            page.locator('#managementDialog').wait_for(state='hidden')
            self.assertEqual(FixtureHandler.member_patches[-1]['state'], 'disabled')
            page.locator('[data-member-edit="new-member"]').click()
            self.assertTrue(page.locator('input[name="managementMemberStateChoice"][value="disabled"]').is_checked(), 'second edit must use the latest saved member state')
            page.locator('#managementDialog button[onclick="ManagementSettings.closeDialog()"]').click()

            page.locator('.nav [data-view="platform"]').click()
            page.locator('.settings-tabs [data-settings="platformAdmins"]').click()
            page.locator('[data-platform-admin-edit="platform-bootstrap"]').wait_for()
            self.assertEqual(page.locator('[data-platform-admin-edit="platform-bootstrap"]').count(), 1, 'protected bootstrap administrator may still update password')
            self.assertEqual(page.locator('[data-platform-admin-delete="platform-bootstrap"]').count(), 0, 'protected bootstrap administrator cannot be deleted')
            self.assertTrue(page.locator('.management-refactor tbody tr').first.locator('button.management-danger').is_disabled())
            page.locator('[data-platform-admin-edit="platform-other"]').click()
            patch_count = len(FixtureHandler.platform_patches)
            self.assertEqual(page.locator('#platformAdminPassword').count(), 0, 'administrator edits change account state only')
            page.locator('input[name="platformAdminStateChoice"][value="disabled"]').check()
            page.locator('#managementDialogAccept').click()
            page.locator('#managementDialog').wait_for(state='hidden')
            self.assertEqual(len(FixtureHandler.platform_patches), patch_count + 1)
            self.assertTrue(FixtureHandler.platform_patches[-1]['disabled'])
            self.assertNotIn('password', FixtureHandler.platform_patches[-1])
            page.locator('[data-platform-admin-delete="platform-other"]').click()
            self.assertEqual(page.locator('#managementDialogTitle').inner_text(), '删除管理员')
            page.locator('#managementDialogAccept').click()
            page.locator('#managementDialog').wait_for(state='hidden')
            self.assertIn('/api/v1/platform-administrators/platform-other', FixtureHandler.deletes)

            screenshot_dir = os.environ.get("SETTINGS_UI_SCREENSHOT_DIR")
            if screenshot_dir:
                os.makedirs(screenshot_dir, exist_ok=True)
                page.locator('.settings-tabs [data-settings="members"]').click()
                page.locator('.account-members-card').wait_for()
                self.assertEqual(page.locator('.account-platform-card tbody tr').count(), 2)
                self.assertEqual(page.locator('.account-members-card tbody tr').count(), 3)
                self.assertIn("编辑", page.locator('.account-members-card tbody tr').first.locator('button').first.inner_text())
                page.set_viewport_size({"width": 1440, "height": 1000})
                action_cell = page.locator('.account-members-card tbody tr').first.locator('td').last
                scroll_box = page.locator('.account-members-card .table-scroll')
                action_box, scroll_bounds = action_cell.bounding_box(), scroll_box.bounding_box()
                self.assertIsNotNone(action_box)
                self.assertIsNotNone(scroll_bounds)
                self.assertLessEqual(action_box['x'] + action_box['width'], scroll_bounds['x'] + scroll_bounds['width'], 'desktop member actions are clipped by the table viewport')
                page.screenshot(path=os.path.join(screenshot_dir, "account-management-desktop.png"), full_page=True)
                page.locator('.account-platform-card .primary').click()
                page.locator('#platformAdminUsername').wait_for()
                page.screenshot(path=os.path.join(screenshot_dir, "platform-administrator-create.png"), full_page=True)
                page.evaluate("ManagementSettings.closeDialog()")
                page.set_viewport_size({"width": 1920, "height": 1080})
                page.screenshot(path=os.path.join(screenshot_dir, "account-management-wide.png"), full_page=True)
                page.set_viewport_size({"width": 768, "height": 1024})
                page.screenshot(path=os.path.join(screenshot_dir, "account-management-tablet.png"), full_page=True)
                page.evaluate("ManagementSettings.state.organizationId=''; ManagementSettingsAccess.members()")
                page.locator('.account-members-card button[disabled]').wait_for()
                self.assertIn("尚未选择组织", page.locator('.account-members-card').inner_text())
                page.evaluate("ManagementSettings.state.organizationId='org-a'; ManagementSettingsAccess.members()")

                page.locator('.settings-tabs [data-settings="identities"]').click()
                page.locator('.ssh-identity-card').first.wait_for()
                self.assertEqual(page.locator('.ssh-identity-card').count(), 2)
                self.assertEqual(page.locator('.ssh-identity-card').first.locator('input,textarea').count(), 0)
                page.set_viewport_size({"width": 1440, "height": 1000})
                page.screenshot(path=os.path.join(screenshot_dir, "ssh-identities-desktop.png"), full_page=True)
                page.set_viewport_size({"width": 768, "height": 1024})
                page.screenshot(path=os.path.join(screenshot_dir, "ssh-identities-tablet.png"), full_page=True)

                page.locator('.settings-tabs [data-settings="roles"]').click()
                page.locator('.management-role-summary').first.wait_for()
                page.locator('.management-role-summary button[onclick*="roleForm"]').click()
                page.locator('.role-permission-module').first.wait_for()
                self.assertGreater(page.locator('.role-permission-option input[type="checkbox"]').count(), 10)
                self.assertEqual(page.locator('.role-scope-details').count(), 0, "individual scope controls must not be grouped in a bottom advanced block")
                self.assertTrue(page.locator('[data-role-permission][data-action="gateway.read"] input').is_checked())
                self.assertEqual(page.locator('[data-role-permission][data-action="gateway.read"] [data-role-custom]').inner_text(), "自定义 · 整个组织")
                self.assertIn("有 1 项单独设置", page.locator('[data-role-scope-count]').inner_text())
                self.assertIn("有 1 项历史权限", page.locator('.management-notice').inner_text())
                # Opening and saving an old role must retain its known custom
                # tuple, unknown legacy tuple, and explicit metadata unchanged.
                page.locator('#managementDialogAccept').click()
                page.locator('#managementDialog').wait_for(state="hidden")
                self.assertEqual(FixtureHandler.role_patches[-1], {
                    "name": "运行时角色",
                    "defaultScope": "subtree",
                    "scopeOverrides": ["legacy.export", "gateway.read"],
                    "permissions": [
                        {"action": "gateway.read", "scope": "organization"},
                        {"action": "legacy.export", "scope": "custom_scope"},
                    ],
                })
                page.locator('.management-role-summary button[onclick*="roleForm"]').click()
                page.locator('.role-permission-module').first.wait_for()
                page.set_viewport_size({"width": 1440, "height": 768})
                page.screenshot(path=os.path.join(screenshot_dir, "role-permissions-collapsed-1440x768.png"), full_page=True)
                role_row = page.locator('[data-role-permission][data-action="gateway.read"]')
                role_row.locator('[data-role-scope-toggle]').click()
                self.assertTrue(role_row.locator('input').is_checked(), "expanding scope must not change the permission checkbox")
                self.assertEqual(role_row.locator('[data-role-scope-toggle]').get_attribute('aria-expanded'), "true")
                self.assertFalse(role_row.locator('[data-role-scope]').is_hidden())
                page.screenshot(path=os.path.join(screenshot_dir, "role-permissions-expanded-1440x768.png"), full_page=True)
                custom_scope = role_row.locator('[data-role-scope] select')
                custom_scope.select_option("")
                self.assertEqual(page.locator('[data-role-scope-count]').inner_text(), "")
                self.assertTrue(role_row.locator('[data-role-custom]').is_hidden())
                custom_scope.select_option("organization")
                self.assertIn("有 1 项单独设置", page.locator('[data-role-scope-count]').inner_text())
                self.assertFalse(role_row.locator('[data-role-custom]').is_hidden())
                role_row.locator('input').uncheck()
                self.assertEqual(page.locator('[data-role-scope-count]').inner_text(), "")
                self.assertTrue(role_row.locator('[data-role-scope-toggle]').is_hidden())
                self.assertTrue(role_row.locator('[data-role-scope]').is_hidden())
                role_row.locator('input').check()
                self.assertFalse(role_row.locator('[data-role-scope-toggle]').is_hidden())
                self.assertIn("有 1 项单独设置", page.locator('[data-role-scope-count]').inner_text())
                page.set_viewport_size({"width": 768, "height": 1024})
                role_row.locator('[data-role-scope-toggle]').click()
                self.assertTrue(role_row.locator('input').is_checked())
                self.assertFalse(role_row.locator('[data-role-scope]').is_hidden())
                page.screenshot(path=os.path.join(screenshot_dir, "role-permissions-expanded-768x1024.png"), full_page=True)
                page.evaluate("ManagementSettings.closeDialog()")

            # The management identity dialog must send the backend's explicit
            # password/key contract. This exercises the real DOM rather than a
            # copied handler, and never logs fixture credentials.
            page.locator('.nav [data-view="settings"]').click()
            page.locator('.settings-tabs [data-settings="identities"]').click()
            page.locator('.management-action-row .primary').click()
            page.locator("#managementIdentityName").fill("runtime-password")
            self.assertEqual(page.locator("#managementIdentityPassword").get_attribute("type"), "password")
            self.assertTrue(page.locator("#managementIdentityPrivateKeyField").is_hidden())
            page.locator("#managementIdentityPassword").fill("fixture-password")
            page.locator("#managementDialogAccept").click()
            page.locator("#managementDialog").wait_for(state="hidden")

            page.locator('.management-action-row .primary').click()
            page.locator("#managementIdentityName").fill("runtime-key")
            page.locator("#managementIdentityType").select_option("private_key")
            self.assertTrue(page.locator("#managementIdentityPasswordField").is_hidden())
            self.assertFalse(page.locator("#managementIdentityPrivateKeyField").is_hidden())
            page.locator("#managementIdentityPrivateKey").fill("-----BEGIN PRIVATE KEY-----\nfixture\n-----END PRIVATE KEY-----")
            page.locator("#managementDialogAccept").click()
            page.locator("#managementDialog").wait_for(state="hidden")
            self.assertEqual(len(FixtureHandler.identity_posts), 2)
            password_request, key_request = FixtureHandler.identity_posts
            self.assertEqual(password_request.get("authType"), "password")
            self.assertIn("password", password_request)
            self.assertNotIn("privateKey", password_request)
            self.assertEqual(key_request.get("authType"), "private_key")
            self.assertIn("privateKey", key_request)
            self.assertNotIn("password", key_request)

            # Global refresh must never reinsert the retired organization-card
            # board while an access or trash tab is selected; a full reload
            # must restore that tab from the route as well.
            for tab, panel_selector in (("members", ".account-members-card"), ("trash", ".management-trash")):
                page.locator(f'.settings-tabs [data-settings="{tab}"]').click()
                page.locator(f'.settings-tabs [data-settings="{tab}"].active').wait_for()
                page.evaluate("""() => {
                    const root = document.querySelector('#organizationSection'), bad = [];
                    const sample = node => {
                        if (!(node instanceof Element)) return;
                        if (node.matches('#organizationBoard:not([hidden]), .organization-card, #pendingGatewayPanel') || node.querySelector('#organizationBoard:not([hidden]), .organization-card, #pendingGatewayPanel')) bad.push(node.outerHTML.slice(0, 160));
                    };
                    const observer = new MutationObserver(records => records.forEach(record => record.addedNodes.forEach(sample)));
                    observer.observe(root, {childList:true, subtree:true});
                    window.__globalSettingsRefreshProbe = () => { observer.disconnect(); return bad; };
                }""")
                with page.expect_response(lambda response: "/api/v1/organization-directory" in response.url):
                    page.locator("#accountMenu button", has_text="刷新").click()
                page.locator(panel_selector).wait_for()
                page.wait_for_timeout(80)
                self.assertEqual(page.evaluate("window.__globalSettingsRefreshProbe()"), [], f"{tab} refresh inserted a retired organization card")
                self.assertEqual(page.locator(".settings-tabs .active").get_attribute("data-settings"), tab)
                print("RELOAD_BEFORE", page.evaluate("""() => ({url:location.href,hash:location.hash,settingsKeys:Object.keys(localStorage).filter(k=>/remote-ops|settings/i.test(k)).map(k=>[k,localStorage.getItem(k)]),active:ManagementSettings.state.activeTab,title:document.querySelector('.management-refactor h3')?.textContent||'',visible:[...document.querySelectorAll('.settings-tabs [data-settings]')].filter(x=>x.classList.contains('active')).map(x=>x.dataset.settings)})"""))
                page.reload(wait_until="domcontentloaded")
                page.locator("body.authenticated").wait_for()
                page.wait_for_timeout(500)
                print("RELOAD_AFTER", page.evaluate("""() => ({url:location.href,hash:location.hash,settingsKeys:Object.keys(localStorage).filter(k=>/remote-ops|settings/i.test(k)).map(k=>[k,localStorage.getItem(k)]),active:ManagementSettings.state.activeTab,title:document.querySelector('.management-refactor h3')?.textContent||'',visible:[...document.querySelectorAll('.settings-tabs [data-settings]')].filter(x=>x.classList.contains('active')).map(x=>x.dataset.settings)})"""))
                page.locator(f'.settings-tabs [data-settings="{tab}"].active').wait_for()
                page.locator(panel_selector).wait_for()
                self.assertEqual(page.locator("#organizationBoard:not([hidden]), .organization-card, #pendingGatewayPanel").count(), 0, f"{tab} reload restored a retired organization card")

            # The only refresh control is global; it preserves the selected
            # organization and the current settings tab.
            page.locator('.settings-tabs [data-settings="organization"]').click()
            self.assertEqual(page.locator(".management-sidebar-head button", has_text="新建组织").count(), 0)
            page.locator("#accountMenu button", has_text="刷新").click()
            page.locator("#globalOrganizationControl .select-ui").wait_for()
            page.locator("#globalOrganizationControl .select-ui").click()
            page.locator(".select-ui-list:not([hidden])").get_by_role("option", name="运行时组织 B").click()
            self.assertEqual(page.locator(".management-refactor h3").inner_text(), "组织概览")
            self.assertIn("运行时组织 B", page.locator(".global-organization-control").inner_text())
            self.assertEqual(page.locator("#globalOrganizationControl select").input_value(), "org-b")
            self.assertEqual(page.locator(".management-tree button", has_text="组织概览").get_attribute("aria-current"), "page")
            page.locator('[data-department="dept-org-b"]').click()
            self.assertEqual(page.locator(".management-refactor h3").inner_text(), "部门详情 · 运行时组织 B")
            page.locator('.settings-tabs [data-settings="trash"]').click()
            page.locator(".management-refactor", has_text="组织回收站").wait_for()
            self.assertEqual(page.locator(".management-refactor .management-sidebar").count(), 0)
            self.assertEqual(page.locator('.settings-tabs [data-settings="trash"]').get_attribute("aria-selected"), "true")
            self.assertEqual(page.locator('.management-trash-picker, .management-trash .management-org-picker select').count(), 0, "trash must use the sole global organization picker")
            self.assertEqual(page.locator('#globalOrganizationControl select').input_value(), "org-b")
            if os.environ.get("SETTINGS_UI_SCREENSHOT_DIR"):
                page.set_viewport_size({"width": 1440, "height": 1000})
                page.screenshot(path=os.path.join(os.environ["SETTINGS_UI_SCREENSHOT_DIR"], "trash-desktop.png"), full_page=True)
                page.set_viewport_size({"width": 768, "height": 1024})
                page.screenshot(path=os.path.join(os.environ["SETTINGS_UI_SCREENSHOT_DIR"], "trash-tablet.png"), full_page=True)
                page.set_viewport_size({"width": 1024, "height": 900})
            self.assertGreaterEqual(page.locator(".management-refactor button", has_text="恢复").count(), 0)

            # Main navigation away and back keeps a complete settings page.
            page.locator('.nav [data-view="overview"]').click()
            self.assertTrue(page.locator('[data-page="overview"]').is_visible())
            page.locator('.nav [data-view="settings"]').click()
            page.locator(".management-refactor").wait_for()
            self.assertTrue(page.locator(".management-refactor").inner_text().strip())
            page.evaluate("updateLoginStatus({token:'', reason:'changed'})")
            self.assertTrue(page.locator("#topbarControls").is_hidden())
            self.assertTrue(page.locator("#globalOrganizationControl").is_hidden())
            self.assertFalse(errors, "real browser emitted errors:\n" + "\n".join(errors))

            org_requests = [request for request in FixtureHandler.requests if request.startswith("/api/v1/organizations/")]
            self.assertTrue(any("/organizations/org-a/" in request for request in org_requests))
            self.assertTrue(any("/organizations/org-b/" in request for request in org_requests))
            self.assertFalse(any(urlparse(request).path == "/api/v1/users" for request in FixtureHandler.requests))
            browser.close()

    def test_account_password_reset_is_independent_from_edits(self) -> None:
        with sync_playwright() as playwright:
            browser = playwright.chromium.launch(headless=True)
            page = browser.new_page()
            page.set_default_timeout(2500)
            errors: list[str] = []
            page.on("pageerror", lambda error: errors.append(str(error) + "\n" + getattr(error, "stack", "")))
            page.goto(self.base_url + "/admin", wait_until="domcontentloaded")
            page.locator("body.authenticated").wait_for()
            page.locator('.nav [data-view="settings"]').click()
            page.locator('.settings-tabs [data-settings="members"]').click()
            page.locator('[data-member-reset="runtime-operator"]').wait_for()
            page.locator('[data-member-edit="runtime-operator"]').click()
            self.assertEqual(page.locator('#memberResetPassword').count(), 0)
            self.assertEqual(page.locator('#platformAdminPassword').count(), 0)
            page.locator('#managementDialog .form-actions button[type="button"]').click()
            self.assertFalse(page.locator('#managementDialog').evaluate("node => node.open"))
            self.assertEqual(FixtureHandler.member_patches, [])
            page.locator('[data-member-reset="runtime-operator"]').click()
            page.locator('#accountResetPassword').fill('one')
            page.locator('#accountResetPasswordConfirm').fill('two')
            page.locator('#managementDialogAccept').click()
            self.assertEqual(FixtureHandler.password_resets, [])
            page.locator('#managementDialog .form-actions button[type="button"]').click()
            self.assertFalse(page.locator('#managementDialog').evaluate("node => node.open"))
            self.assertEqual(FixtureHandler.member_patches, [])
            page.locator('[data-member-reset="runtime-operator"]').click()
            page.locator('#accountResetPassword').fill('same')
            page.locator('#accountResetPasswordConfirm').fill('same')
            patches = len(FixtureHandler.member_patches)
            page.locator('#managementDialogAccept').click()
            page.locator('[data-member-reset="runtime-operator"]').wait_for()
            self.assertEqual(len(FixtureHandler.password_resets), 1)
            self.assertEqual(len(FixtureHandler.member_patches), patches)
            page.locator('.nav [data-view="platform"]').click()
            page.locator('.settings-tabs [data-settings="platformAdmins"]').click()
            page.locator('[data-platform-admin-reset]').first.click()
            page.locator('#managementDialog .form-actions button[type="button"]').click()
            self.assertFalse(page.locator('#managementDialog').evaluate("node => node.open"))
            self.assertFalse(errors, errors)
            browser.close()

if __name__ == "__main__":
    unittest.main(verbosity=2)
