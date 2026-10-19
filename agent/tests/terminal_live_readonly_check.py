"""Inspect deployed UI layouts using GET only; never send device input/config writes."""
from pathlib import Path
from playwright.sync_api import sync_playwright


def main():
    artifacts = Path(__file__).parent / 'artifacts-terminal-ui-20261019'
    artifacts.mkdir(exist_ok=True)
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch()
        for host in ('192.168.1.75', '192.168.1.90'):
            for width, height, layout in ((1366, 900, 'desktop'), (390, 844, 'mobile')):
                page = browser.new_page(viewport={'width': width, 'height': height})
                page.set_default_timeout(15000)
                errors, writes = [], []
                page.on('pageerror', lambda error: errors.append(str(error)))

                def guard(route):
                    if route.request.method not in ('GET', 'HEAD'):
                        writes.append(route.request.url)
                        route.abort()
                    else:
                        route.continue_()

                page.route('**/*', guard)
                page.goto(f'http://{host}/', wait_until='domcontentloaded')
                page.wait_for_function("!document.getElementById('topHostname').textContent.includes('读取')")
                labels = [text.strip() for text in page.locator('.primary-nav button').all_text_contents()]
                assert labels == ['大屏设置', '设备维护', '网络设置', '远程大屏'], labels
                assert page.locator('#page-input, [data-page="input"]').count() == 0
                assert page.locator('#inputText').count() == 1
                assert page.locator('#sideIp, #sideHostname, #deviceDetails, #versionDetails').count() == 0
                assert page.locator('#sideVersion').count() == 1
                assert page.locator('[data-key="Return"]').count() == 1
                for name in ('screen', 'maintenance', 'network', 'remote'):
                    page.locator(f'[data-page="{name}"]').click()
                    assert page.locator(f'#page-{name}').is_visible()
                    assert page.evaluate('document.documentElement.scrollWidth') <= width
                assert page.locator('[data-key="ctrl+alt+s"]').is_visible()
                page.locator('#remoteImage').wait_for(state='visible')
                page.locator('#inputText').fill('仅检查本地草稿，不发送到大屏')
                page.locator('[data-page="screen"]').click()
                page.locator('[data-page="remote"]').click()
                assert page.locator('#inputText').input_value() == '仅检查本地草稿，不发送到大屏'
                assert page.locator('[data-key="ctrl+alt+s"]').is_visible()
                page.locator('#remoteImage').wait_for(state='visible')
                page.locator('#inputText').fill('')
                duplicates = page.evaluate("""() => {
                  const ids = [...document.querySelectorAll('[id]')].map(node => node.id);
                  return ids.filter((id, index) => ids.indexOf(id) !== index);
                }""")
                assert not duplicates, duplicates
                assert not errors, errors
                assert not writes, writes
                page.evaluate('window.scrollTo(0,0)')
                page.screenshot(path=str(artifacts / f'live-{host.rsplit(".", 1)[-1]}-{layout}.png'), full_page=True)
                print(f'{host} {layout}: four sections, single text input/Enter, screenshot visible, no horizontal overflow, no JS errors, no device writes')
                page.close()
        browser.close()


if __name__ == '__main__':
    main()
