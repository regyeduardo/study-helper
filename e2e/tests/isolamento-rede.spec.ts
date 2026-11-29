import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'

import { expect, type Page, type Request, test } from '@playwright/test'

import { FakeDrive, useFakeGoogle } from '../fixtures/fake-google'

/**
 * Spec 008 (T054, SC-001, FR-001): with "Usar a estrutura do app" on, the browser talks ONLY to its own origin and to the app's API.
 * Every request the page makes after the structure is on is checked; any other origin (Google, an AI provider, a share-worker, a
 * temporary host, Google Fonts, Turnstile…) fails the test with the list of what leaked. The one exception in the spec, an external
 * `<img>` written inside a note's markdown, is not exercised here, so no exception is open.
 * Run: cd e2e && npx playwright test -c playwright.isolamento.config.ts
 */

const APP = `http://localhost:${process.env.E2E_APP_PORT}`
const API = `http://localhost:${process.env.E2E_API_PORT}`
const PASSWORD = 'senha-de-teste-123'
const EMAIL = 'pessoa@teste.local'
const NOTE_TEXT = 'Fotossíntese transforma luz em energia química.'
let CODE = ''

function createCode(): void {
  const run = `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`.toUpperCase()
  CODE = `ISO${run}`
  const db = new DatabaseSync(path.join(process.env.E2E_DIR!, 'estudo.db'))
  const now = new Date()
  db.prepare(`INSERT INTO promo_codes (id, code, max_uses, uses, valid_until, made_for, created_at) VALUES (?, ?, 1, 0, ?, 'isolamento de rede', ?)`).run(
    `iso-${run}`,
    CODE,
    new Date(now.getTime() + 86_400_000).toISOString(),
    now.toISOString(),
  )
  db.close()
}

const ALLOWED = new Set([new URL(APP).origin, new URL(API).origin])

/** What left for an origin other than the app's and the API's. */
function watchNetwork(page: Page): string[] {
  const leaked: string[] = []
  page.on('request', (request: Request) => {
    const url = request.url()
    if (url.startsWith('data:') || url.startsWith('blob:') || url.startsWith('about:')) return
    let origin = ''
    try {
      origin = new URL(url).origin
    } catch {
      return
    }
    if (!ALLOWED.has(origin)) leaked.push(`${request.method()} ${url} (${request.resourceType()})`)
  })
  return leaked
}

async function openApp(page: Page): Promise<void> {
  for (let attempt = 1; ; attempt++) {
    await (attempt === 1 ? page.goto(APP) : page.reload())
    try {
      await expect(page.getByRole('button', { name: 'Configurações' }).first()).toBeVisible({ timeout: 30_000 })
      return
    } catch (error) {
      if (attempt === 3) throw error
    }
  }
}

const settingsOf = (page: Page) => page.getByRole('dialog', { name: 'Configurações' })

async function openSettings(page: Page, section: string) {
  await page.getByRole('button', { name: 'Configurações' }).first().click()
  await settingsOf(page).getByRole('button', { name: section, exact: true }).click()
  return settingsOf(page)
}

async function closeSettings(page: Page) {
  await settingsOf(page).getByRole('button', { name: 'Fechar', exact: true }).click()
  await expect(settingsOf(page)).toBeHidden()
}

test('com a estrutura ligada, o navegador só fala com o próprio app e com a API (SC-001)', async ({ browser }) => {
  createCode()
  const drive = new FakeDrive()
  const context = await browser.newContext({ viewport: { width: 1400, height: 900 } })
  await useFakeGoogle(context, drive, API)
  const page = await context.newPage()
  await page.addLocatorHandler(page.getByRole('dialog', { name: 'Quanto o app pode usar do seu Drive?' }), dialog => dialog.getByRole('button', { name: 'Salvar' }).click())

  // before: the structure is off, the browser may talk to Google as always (FR-029)
  await openApp(page)
  const settings = await openSettings(page, 'Outros')
  await settings.getByRole('switch', { name: 'Usar a estrutura do app' }).click()
  const signIn = page.getByRole('dialog', { name: 'Entrar no Estudo' })
  await signIn.getByRole('button', { name: 'Não tem conta? Criar com e-mail e senha' }).click()
  await signIn.getByLabel('Nome').fill('Pessoa Teste')
  await signIn.getByLabel('E-mail').fill(EMAIL)
  await signIn.getByLabel('Senha', { exact: true }).fill(PASSWORD)
  await signIn.getByRole('button', { name: 'Criar conta', exact: true }).click()
  await expect(page.getByText('Levando a biblioteca para a sua conta')).toBeHidden({ timeout: 60_000 })
  const code = page.getByRole('dialog', { name: 'Usar a estrutura do app' })
  await code.getByLabel('Código').fill(CODE)
  await code.getByRole('button', { name: 'Liberar' }).click()
  await expect(settings.getByRole('switch', { name: 'Usar a estrutura do app' })).toHaveAttribute('aria-checked', 'true')
  await closeSettings(page)

  // from here on, every request is watched: a fresh load with the structure on
  const leaked = watchNetwork(page)
  await openApp(page)

  // a note kept in the App
  await page.getByRole('button', { name: 'Novo', exact: true }).first().click()
  const fresh = page.getByRole('dialog', { name: 'Novo conteúdo' })
  await fresh.getByRole('button', { name: 'Texto', exact: true }).click()
  await fresh.getByRole('textbox', { name: 'Texto' }).fill(NOTE_TEXT)
  await fresh.getByRole('radio', { name: /Só guardar para ler/ }).click()
  await fresh.getByLabel('Nome (opcional)').fill('Biologia')
  await fresh.getByRole('button', { name: 'Guardar', exact: true }).click()
  await expect(page).toHaveURL(/\/arquivo\/.+/)
  await expect(page.getByText(NOTE_TEXT)).toBeVisible()

  // Configurações: no personal AI nor Links (FR-006); the App's space with "Compartilhamentos" (FR-023)
  await page.getByRole('button', { name: 'Configurações' }).first().click()
  await expect(settingsOf(page).getByRole('button', { name: 'Inteligência artificial', exact: true })).toHaveCount(0)
  await expect(settingsOf(page).getByRole('button', { name: 'Links', exact: true })).toHaveCount(0)
  await settingsOf(page).getByRole('button', { name: 'Armazenamento', exact: true }).click()
  await expect(settingsOf(page).getByText('Compartilhamentos')).toBeVisible()
  await closeSettings(page)

  // sharing goes through the API, never the share-worker nor Turnstile (FR-022)
  await page.getByRole('button', { name: 'Mais opções do documento' }).click()
  await page.getByRole('menu').getByRole('button', { name: 'Compartilhar', exact: true }).click()
  const share = page.getByRole('dialog', { name: /Compartilhar/ })
  await share.getByRole('button', { name: 'Compartilhar', exact: true }).click()
  await expect(share.getByLabel('Link público, só para leitura')).toHaveValue(/\/s\/|\/shared\//)

  // the page settles (late fonts, live channel) before the verdict
  await page.waitForTimeout(1500)
  expect(leaked, `pedidos para fora do app e da API:\n${leaked.join('\n')}`).toEqual([])
  await context.close()
})
