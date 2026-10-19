#!/usr/bin/env python3
"""Focused real-Chromium recycle-bin interaction coverage."""
import sys
import unittest
sys.path.insert(0, 'server-go/tests')
import settings_runtime_browser_test as _runtime
from playwright.sync_api import sync_playwright


class TrashBrowserSmoke(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        _runtime.SettingsRuntimeBrowserTest.setUpClass(); cls.url = _runtime.SettingsRuntimeBrowserTest.base_url
    @classmethod
    def tearDownClass(cls): _runtime.SettingsRuntimeBrowserTest.tearDownClass()
    def test_disabled_cancel_and_partial_batch(self):
        with sync_playwright() as p:
            b=p.chromium.launch(headless=True); page=b.new_page(); page.set_default_timeout(5000); errors=[]; calls=[]
            page.on('pageerror',lambda e:errors.append(str(e)))
            page.on('request',lambda r: print('REQ',r.url,flush=True))
            print('step: goto',flush=True)
            page.goto(self.url+'/admin',wait_until='domcontentloaded'); page.locator('body.authenticated').wait_for()
            page.wait_for_timeout(600)
            print('step: authenticated',flush=True)
            page.evaluate("""() => { ManagementSettings.state.organizationId='org-a'; ManagementSettings.state.trash=[{id:'ok',name:'OK',kind:'department',deletedAt:'2026-09-01'},{id:'held',name:'Held',kind:'department',deletedAt:'2026-09-01'}]; ManagementSettings.showTrash() }""")
            print('rows',page.locator('[data-trash-id]').count(),page.evaluate('ManagementSettings.state.trash'),flush=True); self.assertTrue(page.locator('#managementBatchRestore').is_disabled())
            self.assertTrue(page.locator('#managementBatchPurge').is_disabled())
            print('step: disabled',flush=True)
            page.locator('[data-trash-id="ok"]').check(); page.locator('#managementBatchPurge').click()
            print('step: dialog',flush=True)
            page.locator('#confirmDialog').get_by_text('取消',exact=True).click()
            print('step: cancelled',flush=True)
            self.assertEqual(calls, [], 'cancel must not issue a delete')
            def route(route):
                calls.append(route.request.url)
                route.fulfill(status=200 if route.request.url.endswith('/ok/purge') else 409, body='{}')
            page.route('**/purge',route)
            # A real refresh receives the failed record from the server; keep
            # that response in the fixture so the assertion checks the UI's
            # visible preservation rather than merely the request list.
            page.route('**/organizations/org-a/trash?kind=department', lambda route: route.fulfill(status=200, content_type='application/json', body='[{"id":"held","name":"Held","kind":"department","deletedAt":"2026-09-01"}]'))
            page.locator('[data-trash-id="held"]').check(); page.locator('#managementBatchPurge').click(); page.locator('#confirmAccept').click()
            print('step: confirmed',flush=True)
            page.wait_for_timeout(250)
            self.assertEqual(sorted(calls), sorted([self.url+'/api/v1/organizations/org-a/trash/department/ok/purge',self.url+'/api/v1/organizations/org-a/trash/department/held/purge']))

            self.assertEqual(page.locator('[data-trash-id="held"]').count(), 1, 'failed purge must remain in the refreshed bin')
            self.assertFalse(errors,errors); b.close()

if __name__ == '__main__': unittest.main(verbosity=2)
