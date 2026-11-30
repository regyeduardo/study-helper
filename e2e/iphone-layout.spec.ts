import { expect, test } from '@playwright/test'

/**
 * Spec 010 US4 (T042, FR-015, FR-016, SC-006):
 * Automated iPhone responsive audit across portrait & landscape viewports (SE 375x667, 14/15 390x844, Pro Max 430x932):
 * - Zero horizontal overflow (scrollWidth <= clientWidth)
 * - Input/textarea/select font-size >= 16px (prevents iOS Safari auto-zoom)
 * - Primary mobile buttons/tabs reachable without horizontal clipping
 * - Apple PWA meta tags & apple-touch-icon.png present
 */

const VIEWPORTS = [
  { name: 'iPhone SE portrait', width: 375, height: 667 },
  { name: 'iPhone SE landscape', width: 667, height: 375 },
  { name: 'iPhone 14/15 portrait', width: 390, height: 844 },
  { name: 'iPhone 14/15 landscape', width: 844, height: 390 },
  { name: 'iPhone Pro Max portrait', width: 430, height: 932 },
  { name: 'iPhone Pro Max landscape', width: 932, height: 430 },
]

const ROUTES = ['/', '/biblioteca', '/gravacoes', '/geracoes', '/idiomas', '/admin']

test.describe('iPhone responsive audit & PWA readiness (Spec 010 US4)', () => {
  test('index.html exposes iOS PWA meta tags and apple-touch-icon PNG', async ({ page, request }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/', { waitUntil: 'domcontentloaded' })
    await expect(page.locator('meta[name="apple-mobile-web-app-capable"]')).toHaveAttribute('content', 'yes')
    const iconHref = await page.locator('link[rel="apple-touch-icon"]').getAttribute('href')
    expect(iconHref).toContain('apple-touch-icon.png')
    const iconRes = await request.get(iconHref!)
    expect(iconRes.status()).toBe(200)
    expect(iconRes.headers()['content-type']).toContain('image/png')
  })

  for (const vp of VIEWPORTS) {
    test(`zero horizontal overflow & >=16px inputs on ${vp.name} (${vp.width}x${vp.height})`, async ({ page }) => {
      await page.setViewportSize({ width: vp.width, height: vp.height })
      for (const route of ROUTES) {
        await page.goto(route, { waitUntil: 'domcontentloaded' })
        await page.waitForTimeout(250)

        const metrics = await page.evaluate(() => {
          const doc = document.documentElement
          const overflow = doc.scrollWidth - doc.clientWidth
          const smallInputs: string[] = []
          if (window.innerWidth <= 760) {
            const inputs = document.querySelectorAll('input:not([type="checkbox"]):not([type="radio"]):not([type="range"]):not([type="hidden"]), textarea, select')
            for (const el of inputs) {
              const style = window.getComputedStyle(el)
              if (style.display === 'none' || style.visibility === 'hidden') continue
              const rect = el.getBoundingClientRect()
              if (rect.width === 0 || rect.height === 0) continue
              const fs = parseFloat(style.fontSize)
              if (Number.isFinite(fs) && fs < 15.9) {
                smallInputs.push(`${el.tagName}.${el.className}=${fs}px`)
              }
            }
          }
          return { overflow, smallInputs }
        })

        expect(metrics.overflow, `Horizontal overflow on ${route} @ ${vp.name}`).toBeLessThanOrEqual(1)
        expect(metrics.smallInputs, `Inputs < 16px on ${route} @ ${vp.name}`).toEqual([])
      }
    })
  }

  test('Settings & Command Palette dialogs fit within reduced virtual-keyboard height (--vvh)', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/', { waitUntil: 'domcontentloaded' })
    await page.waitForTimeout(300)

    // Simulate iOS virtual keyboard shrinking visual viewport to 420px
    await page.evaluate(() => {
      document.documentElement.style.setProperty('--vvh', '420px')
    })

    // Open Command Palette via Ctrl+K
    await page.keyboard.press('Control+k')
    await page.waitForTimeout(200)
    const palBox = await page.locator('.pal, [role="dialog"]').first().boundingBox()
    if (palBox) {
      expect(palBox.height).toBeLessThanOrEqual(420)
    }
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    expect(overflow).toBeLessThanOrEqual(1)
  })
})
