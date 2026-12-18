"""Exercise the real Headscale client enrollment UI with a simulated control plane."""
import os
import threading
import unittest
from functools import partial
from http.server import ThreadingHTTPServer
from urllib.parse import urlparse

from playwright.sync_api import expect, sync_playwright

from device_service_settings_browser_test import Fixture, WEB


ADMIN = "/api/v1/admin/headscale/clients"
OWNER = "/api/v1/me/headscale/clients"
GRANTS = "/api/v1/admin/headscale/client-grants"
REGISTRATION = "d235ee76-0af6-4628-a698-27caee703034"


class StaticFixture(Fixture):
    def do_GET(self):
        path = urlparse(self.path).path
        if path in ("/headscale.js", "/headscale-clients.js", "/headscale-derp.js", "/headscale-lan.js"):
            raw = (WEB / path[1:]).read_bytes()
            self.send_response(200)
            self.send_header("Content-Type", "text/javascript")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)
            return
        super().do_GET()


class EnrollmentAPI:
    def __init__(self):
        self.registration = None
        self.grants = []
        self.posts = []
        self.fail_policy = False

    def respond(self, admin, route):
        path = urlparse(route.request.url).path
        if path == "/api/v1/auth/me":
            route.fulfill(json={
                "username": "administrator" if admin else "technician",
                "role": "admin" if admin else "operator",
                "platformAdmin": admin,
                "expiresAt": "2099-01-01T00:00:00Z",
            })
            return
        if path == "/api/v1/admin/headscale/status":
            route.fulfill(json={"configured": True, "connected": True})
            return
        if path == "/api/v1/admin/headscale/nodes":
            route.fulfill(json={"nodes": []})
            return
        if path == "/api/v1/gateways":
            route.fulfill(json=[{"gatewayId":"gateway-a","name":"测试网关","canteenId":"canteen"}])
            return
        if path == "/api/v1/admin/headscale/lan-grants":
            route.fulfill(json={"grants":[]})
            return
        if path not in (ADMIN, OWNER, GRANTS):
            route.fallback()
            return
        if not admin and path in (ADMIN, GRANTS):
            route.fulfill(status=403, body="platform administrator required")
            return
        if route.request.method == "GET":
            if path == GRANTS:
                route.fulfill(json={"grants": self.grants, "status": {
                    "appliedSha256": "fixture-policy-sha",
                    "activeGrants": len(self.grants),
                    "lastError": "控制面连接失败" if self.fail_policy else "",
                }})
            else:
                route.fulfill(json={"headscaleUrl":"https://hs.test", "clients": [self.registration] if self.registration else []})
            return
        body = route.request.post_data_json
        self.posts.append((path, body))
        if path == GRANTS:
            self.grants = [{key: body[key] for key in ("clientId", "gatewayId", "port", "scope") if key in body}] if body["enabled"] else []
            route.fulfill(json={"saved": True, "verified": True})
            return
        result = {"id": REGISTRATION}
        if body["action"] == "apply":
            self.registration = {"id": REGISTRATION, "username": "technician", "name":body["name"],
                                 "state":"pending", "createdAt":"2026-12-17T00:00:00Z"}
        elif body["action"] == "approve":
            self.registration.update(state="registered", nodeId="42")
        elif body["action"] == "revoke":
            self.registration["state"] = "revoked"
            self.grants = []
            result["policySynced"] = not self.fail_policy
        route.fulfill(json=result)


class HeadscaleClientsBrowserTest(unittest.TestCase):
    def test_native_registration_and_revoke(self):
        mock = EnrollmentAPI()
        server = ThreadingHTTPServer(("127.0.0.1", 0), StaticFixture)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        self.addCleanup(server.server_close)
        self.addCleanup(thread.join, 3)
        self.addCleanup(server.shutdown)
        url = f"http://127.0.0.1:{server.server_port}/admin"
        with sync_playwright() as playwright:
            browser = getattr(playwright, os.getenv("PLAYWRIGHT_BROWSER", "chromium")).launch()
            errors = []
            admin = browser.new_page()
            owner = browser.new_page()
            for page, has_admin_role in ((admin, True), (owner, False)):
                page.set_default_timeout(8000)
                page.on("pageerror", lambda error: errors.append(str(error)))
                page.route("**/api/v1/**", partial(mock.respond, has_admin_role))
                page.goto(url)
                page.locator("body.authenticated").wait_for()

            owner.locator("#profileMenu summary").click()
            owner.get_by_role("button", name="我的客户端").click()
            dialog = owner.get_by_role("dialog")
            expect(dialog.get_by_label("注册链接")).to_have_count(0)
            dialog.get_by_role("button",name="sing-box").click()
            expect(dialog.locator("code")).to_have_text("https://hs.test")
            owner.goto(url+"?entry=client#join=hskey-authreq-abc")
            dialog.get_by_label("客户端名称").fill("办公电脑")

            dialog.get_by_role("button", name="确认申请入网").click()
            expect(dialog.get_by_text("待审批", exact=True)).to_be_visible()
            admin.locator('.nav [data-view="platform"]').click()
            admin.get_by_role("tab", name="组网管理", exact=True).click()
            admin.get_by_role("button", name="待审批申请 1").click()
            panel = admin.locator("#headscaleClients")
            admin.on("dialog", lambda d: (errors.append(d.message), d.dismiss()))
            panel.get_by_role("button",name="批准入网").click()
            admin.locator("#confirmDialog [value=cancel]").click()
            self.assertEqual(len(mock.posts),1)
            panel.get_by_role("button",name="批准入网").click()
            admin.locator("#confirmAccept").click()
            expect(panel.get_by_text("已批准入网。", exact=False)).to_be_visible()
            dialog.get_by_role("button", name="刷新状态").click()
            expect(dialog.get_by_text("已入网",exact=True)).to_be_visible()
            mock.registration["connections"] = [
                {"gatewayId":"gateway-a","site":1,"network":"192.168.1.0/24","port":0},
                {"gatewayId":"gateway-b","site":2,"network":"192.168.1.95/32","port":22},
            ]
            owner.evaluate("""() => {
                resources.devices=[{id:'dev',gatewayId:'gateway-a',currentIp:'192.168.1.95/32',isFixed:true}];
                resources.gateways.push({gatewayId:'gateway-b',name:'B'});
            }""")
            dialog.get_by_role("button",name="刷新状态").click()
            dialog.locator(".mesh-group > summary").click()
            for summary in dialog.locator(".mesh-gateway summary").all():
                summary.click()
            expect(dialog.locator(".mesh-group .copy-value")).to_have_text([
                "fd7a:115c:a1e0:b1a:0:1:c0a8:15f", "fd7a:115c:a1e0:b1a:0:2:c0a8:15f"])
            for width in (1440,390):
                owner.set_viewport_size({"width":width,"height":560})
                self.assertTrue(dialog.evaluate("""d=>{
                    const body=d.querySelector('.modal-body'), close=d.querySelector('.client-close');
                    body.scrollTop=0;
                    const y=close.getBoundingClientRect().top;
                    body.scrollTop=body.scrollHeight;
                    return body.scrollTop>0 && close.getBoundingClientRect().top===y &&
                      body.getBoundingClientRect().right<d.getBoundingClientRect().right &&
                      d.scrollHeight===d.clientHeight && body.scrollWidth===body.clientWidth &&
                      getComputedStyle(document.body).overflowY==='hidden';
                }"""))
            dialog.get_by_role("button",name="关闭").click()
            self.assertIsNone(owner.evaluate("meshDestination('gateway-b','192.168.1.95',80)"))
            owner.evaluate("temporaryAccess('gateway-a')")
            owner.fill("#temporaryHost","192.168.1.95")
            owner.fill("#temporaryPort","8081")
            expect(owner.locator("#temporaryMesh a")).to_have_attribute("href","http://[fd7a:115c:a1e0:b1a:0:1:c0a8:15f]:8081/")
            owner.fill("#temporaryHost","192.168.2.95")
            expect(owner.locator("#temporaryMesh a")).to_have_count(0)
            admin.get_by_role("button",name="访问授权").click()
            grants = admin.locator("#headscaleLAN")
            grants.locator('select[aria-label="已登记客户端"]').select_option(REGISTRATION, force=True)
            grants.locator('select[aria-label="授权范围"]').select_option("gateway-a", force=True)
            grants.locator('select[aria-label="设备"]').select_option("gateway", force=True)
            grants.locator('select[aria-label="服务"]').select_option("ssh", force=True)
            grants.get_by_role("button", name="登记授权").click()
            expect(grants.get_by_text("授权已登记。")).to_be_visible()
            grants.get_by_role("button", name="移除授权").click()
            expect(grants.get_by_role("button", name="移除授权")).to_have_count(0)
            grants.locator('select[aria-label="授权范围"]').select_option("@mesh",force=True)
            expect(grants.locator('select[aria-label="设备"]').locator("..")).to_be_hidden()
            grants.get_by_role("button",name="登记授权").click()
            admin.locator("#confirmAccept").click()
            expect(grants.get_by_role("cell",name="完全互访 · 含内网")).to_be_visible()
            table = grants.locator(".gateway-grants")
            expect(table.locator("th")).to_have_text(["客户端","授权范围","有效期","操作"])
            gap = table.evaluate("t => t.getBoundingClientRect().right - t.querySelector('button').getBoundingClientRect().right")
            self.assertTrue(12 <= gap <= 16, gap)
            grants.get_by_role("button",name="移除授权").click()
            admin.locator("#confirmAccept").click()
            expect(grants.get_by_role("button",name="移除授权")).to_have_count(0)
            admin.get_by_role("button",name="客户端管理").click()
            panel.get_by_role("button",name="已入网 1").click()
            panel.get_by_role("button",name="撤销入网").click()
            admin.locator("#confirmAccept").click()
            expect(panel.get_by_text("已撤销客户端权限。")).to_be_visible()
            self.assertEqual(mock.posts, [
                (OWNER, {"action":"apply","name":"办公电脑","authId":"hskey-authreq-abc"}),
                (ADMIN, {"action":"approve","id":REGISTRATION}),
                (GRANTS, {"clientId": REGISTRATION, "gatewayId":"gateway-a","port":22,"enabled":True}),
                (GRANTS, {"clientId": REGISTRATION, "gatewayId":"gateway-a","port":22,"enabled":False}),
                (GRANTS, {"clientId":REGISTRATION,"scope":"mesh","enabled":True}),
                (GRANTS, {"clientId":REGISTRATION,"scope":"mesh","enabled":False}),
                (ADMIN, {"action":"revoke","id":REGISTRATION}),
            ])
            self.assertEqual(errors, [])
            browser.close()


if __name__ == "__main__":
    unittest.main(verbosity=2)
