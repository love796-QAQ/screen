"""Exercise the LAN authorization panel against simulated server responses."""
import os
import unittest
from pathlib import Path
from urllib.parse import urlparse

from playwright.sync_api import expect, sync_playwright


SCRIPT = Path(__file__).resolve().parents[1] / "web" / "headscale-lan.js"
LAN = "/api/v1/admin/headscale/lan-grants"


class HeadscaleLANBrowserTest(unittest.TestCase):
    def test_grant_and_revoke_one_of_two_overlapping_devices(self):
        devices = [
            {"id": "device-a", "name": "学校甲设备", "gatewayId": "gateway-a",
             "currentIp": "192.168.1.10", "webEnabled": True},
            {"id": "device-b", "name": "学校乙设备", "gatewayId": "gateway-b",
             "currentIp": "192.168.1.10", "sshEnabled": True},
        ]
        grants = [{
            "id": "grant-b", "clientId": "client", "gatewayId": "gateway-b",
            "deviceId": "device-b", "serviceKind": "ssh", "targetIp": "192.168.1.10",
            "targetPort": 22, "viaAddress": "[fd7a:115c:a1e0:b1a:0:2:c0a8:10a]:22",
        }]
        posts = []

        def respond(route):
            request = route.request
            path = urlparse(request.url).path
            if path == "/":
                route.fulfill(content_type="text/html", body='<div id="headscaleLAN"></div>')
            elif path == "/api/v1/admin/headscale/clients":
                route.fulfill(json={"clients": [
                    {"id": "client", "username": "运维", "nodeId": "42", "state": "registered"},
                    {"id": "revoked", "username": "已撤销人员", "nodeId": "99", "state": "revoked"},
                ]})
            elif path == "/api/v1/gateways":
                route.fulfill(json=[
                    {"gatewayId": "gateway-a", "schoolName": "学校甲", "canteenId": "a"},
                    {"gatewayId": "gateway-b", "schoolName": "学校乙", "canteenId": "b"},
                ])
            elif path == "/api/v1/admin/headscale/client-grants":
                route.fulfill(json={"grants": [], "status": {}, "verified": True})
            elif path == "/api/v1/devices":
                route.fulfill(json=devices)
            elif path == LAN and request.method == "GET":
                route.fulfill(json={"grants": grants})
            elif path == LAN and request.method == "POST":
                body = request.post_data_json
                posts.append(body)
                if body["enabled"]:
                    target_port = body.get("targetPort", 80)
                    grants.append({
                        "id": f"grant-a-{target_port}", "clientId": body["clientId"], "gatewayId": "gateway-a",
                        "deviceId": body["deviceId"], "serviceKind": body["serviceKind"],
                        "targetIp": "192.168.1.10", "targetPort": target_port, "viaAddress": f"[fd7a:115c:a1e0:b1a:0:1:c0a8:10a]:{target_port}",
                        "expiresAt": body.get("expiresAt"), "routeReady": True,
                    })
                else:
                    grants[:] = [grant for grant in grants if not (
                        grant["deviceId"] == body["deviceId"] and grant["serviceKind"] == body["serviceKind"]
                        and ("targetPort" not in body or grant["targetPort"] == body["targetPort"])
                    )]
                route.fulfill(json={"saved": True, "verified": not body["enabled"]})
            else:
                route.abort()

        with sync_playwright() as playwright:
            browser = getattr(playwright, os.getenv("PLAYWRIGHT_BROWSER", "chromium")).launch()
            page = browser.new_page()
            page.route("**/*", respond)
            page.goto("http://panel.test/")
            page.evaluate("""() => {
              window.RemoteOpsAuth = {token: () => 'session'};
              window.platformAdmin = false;
              window.resources = {};
              window.loadMeshClients = async () => [];
              window.isPlatformAdmin = () => window.platformAdmin;
              window.api = async (url, options) => (await fetch(url, options)).json();
            }""")
            page.add_script_tag(path=SCRIPT)
            page.evaluate("window.loadHeadscaleLAN()")
            expect(page.get_by_role("heading")).to_have_count(0)
            page.evaluate("window.platformAdmin = true; window.loadHeadscaleLAN()")
            page.get_by_label("已登记客户端").select_option("client")
            expect(page.get_by_label("已登记客户端").locator("option")).to_have_count(2)
            page.get_by_label("授权范围").select_option("gateway-a")
            page.get_by_label("设备", exact=True).select_option("device-a")
            expect(page.get_by_label("服务", exact=True)).to_have_value("web")
            page.get_by_role("button", name="登记授权").click()
            rows = page.get_by_role("row")
            row_a = rows.filter(has_text="学校甲设备")
            expect(row_a).to_contain_text("[fd7a:115c:a1e0:b1a:0:1:c0a8:10a]:80")
            expect(row_a).to_contain_text("192.168.1.10:80")
            expect(row_a).to_contain_text("路由已批准")
            expect(row_a.get_by_role("link", name="打开 Web")).to_have_attribute("href", "http://[fd7a:115c:a1e0:b1a:0:1:c0a8:10a]/")
            row_b = rows.filter(has_text="学校乙设备")
            expect(row_b).to_contain_text("[fd7a:115c:a1e0:b1a:0:2:c0a8:10a]:22")
            expect(row_b).to_contain_text("未知")
            expect(page.get_by_role("status")).to_have_text("授权已登记。策略待确认。")
            row_a.get_by_role("button", name="移除授权").click()
            expect(row_a).to_have_count(0)
            expect(rows.filter(has_text="学校乙设备")).to_have_count(1)
            service = page.get_by_label("服务", exact=True)
            port = page.get_by_label("目标端口")
            submit = page.get_by_role("button", name="登记授权")
            expect(port).to_be_hidden()
            page.get_by_label("授权范围").select_option("gateway-a")
            page.get_by_label("设备", exact=True).select_option("device-a")
            service.select_option("tcp")
            expect(port).to_be_visible()

            port.fill("65536")
            submit.click()
            self.assertFalse(port.evaluate("input => input.validity.valid"))
            self.assertEqual(len(posts), 2)
            for target in (445, 9100):
                service.select_option("tcp")
                port.fill(str(target))
                submit.click()
                expect(rows.filter(has_text=f"192.168.1.10:{target}")).to_have_count(1)
            row_445 = rows.filter(has_text="192.168.1.10:445")
            row_445.get_by_role("button", name="移除授权").click()
            expect(row_445).to_have_count(0)
            expect(rows.filter(has_text="192.168.1.10:9100")).to_have_count(1)
            self.assertEqual(posts, [
                {"clientId": "client", "deviceId": "device-a", "serviceKind": "web", "enabled": True},
                {"clientId": "client", "deviceId": "device-a", "serviceKind": "web", "enabled": False},
                {"clientId": "client", "deviceId": "device-a", "serviceKind": "tcp", "targetPort": 445, "enabled": True},
                {"clientId": "client", "deviceId": "device-a", "serviceKind": "tcp", "targetPort": 9100, "enabled": True},
                {"clientId": "client", "deviceId": "device-a", "serviceKind": "tcp", "targetPort": 445, "enabled": False},
            ])
            page.get_by_label("授权范围").select_option("gateway-a")
            page.get_by_label("设备", exact=True).select_option("device-a")
            service.select_option("udp")
            port.fill("53")
            page.get_by_label("授权有效期").select_option("1")
            submit.click()
            row_udp = rows.filter(has_text="192.168.1.10:53")
            expect(row_udp).to_contain_text("路由已批准")
            self.assertEqual(posts[-1]["serviceKind"], "udp")
            self.assertEqual(posts[-1]["targetPort"], 53)
            self.assertTrue(posts[-1]["expiresAt"].endswith("Z"))
            row_udp.get_by_role("button", name="移除授权").click()
            expect(row_udp).to_have_count(0)
            self.assertEqual(posts[-1]["targetPort"], 53)
            browser.close()


if __name__ == "__main__":
    unittest.main()
