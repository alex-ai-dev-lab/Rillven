import { spawn } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import process from 'node:process'
import { createRequire } from 'node:module'
import { chromium } from 'playwright'

const require = createRequire(import.meta.url)
const axeSource = fs.readFileSync(require.resolve('axe-core/axe.min.js'), 'utf8')

const binary = process.env.QA_BINARY
const dbPath = process.env.QA_DB
const outDir = path.resolve(
  process.env.QA_OUT || '../../qa-artifacts/aurora-secondary-surfaces'
)
const port = Number(process.env.QA_PORT || 4173)
const baseURL = `http://127.0.0.1:${port}`
const username = 'qaadmin'
const password = 'QaRoot123!'
const sessionSecret = 'aurora-secondary-surfaces-2026-08-24'

async function captureScreenshot(page, options) {
  if (process.env.QA_SCREENSHOTS === 'false') return
  await page.screenshot(options)
}

if (!binary || !dbPath) {
  throw new Error('QA_BINARY and QA_DB are required')
}

const publicCases = [
  ['home', '/'],
  ['sign-in', '/sign-in'],
  ['sign-up', '/sign-up'],
  ['forgot-password', '/forgot-password'],
  ['about', '/about'],
  ['pricing', '/pricing'],
  ['privacy-policy', '/privacy-policy'],
  ['user-agreement', '/user-agreement'],
  ['rankings', '/rankings'],
  ['error-401', '/401'],
  ['error-403', '/403'],
  ['error-404', '/404'],
  ['error-500', '/500'],
  ['error-503', '/503'],
]

const authenticatedCases = [
  ['dashboard', '/dashboard/overview'],
  ['keys', '/keys'],
  ['models', '/models/metadata'],
  ['users', '/users'],
  ['profile', '/profile'],
  ['wallet', '/wallet'],
  ['subscriptions', '/subscriptions'],
  ['playground', '/playground'],
  ['redemption-codes', '/redemption-codes'],
  ['channels', '/channels'],
  ['usage-logs', '/usage-logs/common'],
  ['system-settings', '/system-settings'],
  ['settings-site-info', '/system-settings/site/system-info'],
  ['channel-create', '/channels/new'],
]

const themes = ['light', 'dark']
const viewports = [
  ['desktop', { width: 1440, height: 1000 }],
  ['mobile', { width: 375, height: 812 }],
]

fs.mkdirSync(outDir, { recursive: true })
fs.mkdirSync(path.join(outDir, 'screenshots'), { recursive: true })
fs.mkdirSync(path.join(outDir, 'aria'), { recursive: true })

const observations = []
const failures = []
const consoleErrors = []
const pageErrors = []
let serverSequence = 0

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

function sanitize(value) {
  return String(value).replace(/[^A-Za-z0-9_.-]+/g, '-')
}

function normalizePathname(value) {
  if (value === '/') return '/'
  return value.replace(/\/+$/, '') || '/'
}

async function readJson(response) {
  const text = await response.text()
  try {
    return JSON.parse(text)
  } catch {
    throw new Error(
      `Expected JSON from ${response.url()}, got: ${text.slice(0, 500)}`
    )
  }
}

function waitForReadableEnd(stream) {
  if (!stream || stream.readableEnded || stream.destroyed) return Promise.resolve()
  return new Promise((resolve) => {
    let settled = false
    const done = () => {
      if (settled) return
      settled = true
      resolve()
    }
    stream.once('end', done)
    stream.once('close', done)
  })
}

function endWritable(stream) {
  if (!stream || stream.writableFinished || stream.destroyed) return Promise.resolve()
  return new Promise((resolve) => {
    stream.once('finish', resolve)
    stream.end()
  })
}

function waitForChildClose(child) {
  if (
    child.exitCode !== null &&
    child.stdout?.readableEnded &&
    child.stderr?.readableEnded
  ) {
    return Promise.resolve({ code: child.exitCode, signal: child.signalCode })
  }
  return new Promise((resolve) => {
    child.once('close', (code, signal) => resolve({ code, signal }))
  })
}

async function waitForBackend(child) {
  let lastError = null
  for (let attempt = 0; attempt < 120; attempt += 1) {
    if (child.exitCode !== null) {
      throw new Error(`Rillven exited before ready with code ${child.exitCode}`)
    }
    try {
      const response = await fetch(`${baseURL}/api/setup`)
      if (response.ok) return
      lastError = new Error(`setup returned ${response.status}`)
    } catch (error) {
      lastError = error
    }
    await sleep(500)
  }
  throw new Error(`Rillven did not become ready: ${lastError}`)
}

async function startBackend(label) {
  serverSequence += 1
  const logPath = path.join(outDir, `backend-${serverSequence}-${label}.log`)
  const log = fs.createWriteStream(logPath, { flags: 'w' })
  const child = spawn(binary, [], {
    cwd: path.dirname(binary),
    env: {
      ...process.env,
      PORT: String(port),
      SQLITE_PATH: dbPath,
      SESSION_SECRET: sessionSecret,
      COOKIE_SECURE: 'false',
      GIN_MODE: 'release',
      DEBUG: 'false',
      MEMORY_CACHE_ENABLED: 'false',
      OFFICIAL_PRICE_SYNC_ENABLED: 'false',
      UPDATE_TASK: 'false',
      BATCH_UPDATE_ENABLED: 'false',
      NODE_TYPE: 'slave',
      TZ: 'Asia/Taipei',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.stdout.pipe(log, { end: false })
  child.stderr.pipe(log, { end: false })
  const server = { child, log, logPath, closed: false }
  try {
    await waitForBackend(child)
  } catch (error) {
    await stopBackend(server, 'readiness-failure').catch(() => {})
    throw error
  }
  observations.push({ type: 'backend-start', label, logPath })
  return server
}

async function stopBackend(server, reason = 'normal') {
  if (!server || server.closed) return
  server.closed = true
  const { child, log } = server
  const closePromise = waitForChildClose(child)
  if (child.exitCode === null) child.kill('SIGTERM')
  let closeResult = await Promise.race([
    closePromise.then((value) => ({ closed: true, value })),
    sleep(12000).then(() => ({ closed: false, value: null })),
  ])
  if (!closeResult.closed) {
    child.kill('SIGKILL')
    closeResult = { closed: true, value: await closePromise }
  }
  await Promise.all([
    waitForReadableEnd(child.stdout),
    waitForReadableEnd(child.stderr),
  ])
  await endWritable(log)
  observations.push({
    type: 'backend-close',
    reason,
    code: closeResult.value?.code ?? child.exitCode,
    signal: closeResult.value?.signal ?? child.signalCode,
  })
}

async function setupRoot(browser) {
  const context = await browser.newContext({ baseURL })
  try {
    const setupResponse = await context.request.get(`${baseURL}/api/setup`)
    const setupBody = await readJson(setupResponse)
    if (!setupBody.success) throw new Error('GET /api/setup failed')
    if (!setupBody.data?.status) {
      const initializeResponse = await context.request.post(`${baseURL}/api/setup`, {
        data: {
          username,
          password,
          confirmPassword: password,
          SelfUseModeEnabled: false,
          DemoSiteEnabled: false,
        },
      })
      const initializeBody = await readJson(initializeResponse)
      if (!initializeBody.success) {
        throw new Error(`POST /api/setup failed: ${JSON.stringify(initializeBody)}`)
      }
    }
  } finally {
    await context.close()
  }
}

function createContext(browser, theme, viewport) {
  return browser.newContext({
    baseURL,
    viewport,
    deviceScaleFactor: 1,
    locale: 'en-US',
    timezoneId: 'Asia/Taipei',
    colorScheme: theme,
  })
}

async function seedClientState(context, theme, user = null) {
  await context.addCookies([{ name: 'vite-ui-theme', value: theme, url: baseURL }])
  await context.addInitScript(
    ({ selectedTheme, seedUser }) => {
      localStorage.setItem('i18nextLng', 'en-US')
      localStorage.setItem('theme', selectedTheme)
      if (seedUser) {
        localStorage.setItem('user', JSON.stringify(seedUser))
        localStorage.setItem('uid', String(seedUser.id))
      }
    },
    { selectedTheme: theme, seedUser: user }
  )
}

async function loginContext(context, credentials = { username, password }) {
  const page = await context.newPage()
  try {
    await page.goto(`${baseURL}/sign-in`, {waitUntil:'domcontentloaded'})
    await page.getByRole('button', {name:'Continue with password', exact:true}).click()
    await page.locator('input[name="username"]').fill(credentials.username)
    await page.locator('input[name="password"]').fill(credentials.password)
    const loginResponse = page.waitForResponse(response => new URL(response.url()).pathname === '/api/user/login' && response.request().method() === 'POST')
    await page.locator('form button[type="submit"]').click()
    const response = await loginResponse
    const result = await readJson(response)
    if (!response.ok() || !result.success || !result.data?.id) throw new Error('Login failed through the sign-in form')
    await page.waitForURL(/\/dashboard(?:\/|$)/, {timeout:30000})
    return result.data
  } finally {
    await page.close()
  }
}

function attachDiagnostics(page, label) {
  page.on('console', (message) => {
    if (message.type() === 'error') {
      const location = message.location().url
      const url = location ? new URL(location, baseURL).pathname : null
      consoleErrors.push({ label, text: message.text(), url })
    }
  })
  page.on('pageerror', (error) => {
    pageErrors.push({ label, message: error.message, stack: error.stack })
  })
}

async function waitForSurface(page) {
  await page.locator('body').waitFor({ state: 'visible', timeout: 20000 })
  await page
    .locator('[data-qa-route-id]')
    .waitFor({ state: 'attached', timeout: 20000 })
  await sleep(900)
  await page.evaluate(() => document.fonts?.ready)
}

async function runAxe(page) {
  await page.addScriptTag({ content: axeSource })
  return page.evaluate(async () => {
    return window.axe.run(document, {
      runOnly: {
        type: 'tag',
        values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'],
      },
      resultTypes: ['violations'],
    })
  })
}

function compactViolation(violation) {
  return {
    id: violation.id,
    impact: violation.impact,
    help: violation.help,
    helpUrl: violation.helpUrl,
    nodes: violation.nodes.slice(0, 5).map((node) => ({
      target: node.target,
      html: node.html,
      failureSummary: node.failureSummary,
    })),
  }
}

async function auditPage(context, testCase, theme, viewportName, authRequired) {
  const [id, route] = testCase
  const label = `${authRequired ? 'auth' : 'public'}-${id}-${theme}-${viewportName}`
  const page = await context.newPage()
  attachDiagnostics(page, label)
  const beforeConsole = consoleErrors.length
  const beforePageErrors = pageErrors.length
  try {
    // 等待真实统计响应，避免在慢请求的加载态截图后漏掉空数据渲染错误。
    const overviewResponse = id === 'dashboard'
      ? page.waitForResponse((response) => new URL(response.url()).pathname === '/api/data/self', { timeout: 20000 }).catch(() => null)
      : null
    const response = await page.goto(`${baseURL}${route}`, {
      waitUntil: 'domcontentloaded',
    })
    if (overviewResponse) {
      const overview = await overviewResponse
      const payload = overview ? await readJson(overview) : null
      if (!payload?.success || !Array.isArray(payload.data)) {
        failures.push({ label, type: 'overview-array-contract', status: overview?.status() ?? null })
      }
    }
    await waitForSurface(page)
    if (!(await page.locator('html').evaluate((element, expected) => element.classList.contains(expected), theme))) {
      failures.push({ label, type: 'theme-preference-not-applied', expected: theme })
    }
    if (id === 'home') {
      for (const section of await page.locator('main section').all()) {
        await section.scrollIntoViewIfNeeded()
        await sleep(150)
      }
      await page.evaluate(() => window.scrollTo(0, 0))
      await sleep(400)
    }

    const currentURL = page.url()
    const currentPathname = normalizePathname(new URL(currentURL).pathname)
    const expectedPathname = normalizePathname(route)
    if (currentPathname !== expectedPathname) {
      failures.push({
        label,
        type: 'unexpected-route',
        expectedPathname,
        currentPathname,
        currentURL,
      })
    }
    if (authRequired && currentURL.includes('/sign-in')) {
      failures.push({ label, type: 'auth-redirect', currentURL })
    }
    if (!response || response.status() >= 500) {
      failures.push({
        label,
        type: 'navigation-status',
        status: response?.status() ?? null,
        currentURL,
      })
    }

    const routeIdentity = await page
      .locator('[data-qa-route-id]')
      .first()
      .getAttribute('data-qa-route-id')
    if (!routeIdentity) {
      failures.push({ label, type: 'missing-route-identity', currentURL })
    }

    const notFoundCount = await page
      .locator('[data-page-state="not-found"]')
      .count()
    if (id !== 'error-404' && notFoundCount > 0) {
      failures.push({
        label,
        type: 'unexpected-not-found-state',
        routeIdentity,
        currentURL,
      })
    }

    if (id === 'channel-create') {
      const sheet = page.locator('[data-slot="sheet-content"]')
      await sheet.getByLabel(/^Name(?:\s*\*)?$/).waitFor({state:'visible',timeout:20000})
      if (await sheet.count() !== 1) {
        failures.push({label, type:'channel-editor-missing', routeIdentity, currentURL})
      }
    }
    if (viewportName === 'desktop' && (id === 'channels' || id === 'usage-logs')) {
      const tablePage = page.locator('[data-ui="data-table-page"]')
      if (!(await tablePage.isVisible())) failures.push({label,type:'data-table-missing'})
      const layout = await tablePage.getAttribute('data-scroll-mode')
      if (!['contained','page'].includes(layout)) failures.push({label,type:'unknown-table-scroll-layout',layout})
    }

    const overflow = await page.evaluate(() => {
      const root = document.documentElement
      const body = document.body
      return {
        rootScrollWidth: root.scrollWidth,
        rootClientWidth: root.clientWidth,
        bodyScrollWidth: body?.scrollWidth ?? 0,
        bodyClientWidth: body?.clientWidth ?? 0,
      }
    })
    const overflowed =
      overflow.rootScrollWidth > overflow.rootClientWidth + 1 ||
      overflow.bodyScrollWidth > overflow.bodyClientWidth + 1
    if (overflowed) failures.push({ label, type: 'horizontal-overflow', overflow })

    const axe = await runAxe(page)
    const violations = axe.violations.map(compactViolation)
    if (violations.length > 0) {
      failures.push({ label, type: 'axe', violations })
    }

    const ariaPath = path.join(outDir, 'aria', `${sanitize(label)}.txt`)
    try {
      const snapshot = await page.locator('body').ariaSnapshot({ timeout: 10000 })
      fs.writeFileSync(ariaPath, snapshot)
    } catch (error) {
      observations.push({
        type: 'aria-snapshot-unavailable',
        label,
        message: error instanceof Error ? error.message : String(error),
      })
    }

    await captureScreenshot(page, {
      path: path.join(outDir, 'screenshots', `${sanitize(label)}.png`),
      fullPage: true,
    })

    const caseConsoleErrors = consoleErrors.slice(beforeConsole)
    const casePageErrors = pageErrors.slice(beforePageErrors)
    if (caseConsoleErrors.length > 0) {
      failures.push({ label, type: 'console-errors', errors: caseConsoleErrors })
    }
    if (casePageErrors.length > 0) {
      failures.push({ label, type: 'page-errors', errors: casePageErrors })
    }

    observations.push({
      type: 'surface-audit',
      label,
      route,
      currentURL,
      theme,
      viewport: viewportName,
      authRequired,
      routeIdentity,
      notFoundCount,
      overflow,
      axeViolations: violations.length,
      consoleErrors: caseConsoleErrors.length,
      pageErrors: casePageErrors.length,
    })
  } catch (error) {
    const currentURL = page.url()
    const bodyText = await page
      .locator('body')
      .innerText()
      .catch(() => '')
    const caseConsoleErrors = consoleErrors.slice(beforeConsole)
    const casePageErrors = pageErrors.slice(beforePageErrors)
    const screenshotPath = path.join(
      outDir,
      'screenshots',
      `${sanitize(label)}-exception.png`
    )
    await captureScreenshot(page, { path: screenshotPath, fullPage: true }).catch(() => {})
    failures.push({
      label,
      type: 'audit-exception',
      message: error instanceof Error ? error.message : String(error),
      stack: error instanceof Error ? error.stack : undefined,
      currentURL,
      bodyText: bodyText.slice(0, 2000),
      consoleErrors: caseConsoleErrors,
      pageErrors: casePageErrors,
      screenshotPath,
    })
  } finally {
    await page.close()
  }
}

function artifactText() {
  const files = fs.readdirSync(outDir, { withFileTypes: true })
  const chunks = []
  for (const entry of files) {
    if (!entry.isFile()) continue
    const filePath = path.join(outDir, entry.name)
    if (!/\.(json|txt|log)$/i.test(entry.name)) continue
    chunks.push(fs.readFileSync(filePath, 'utf8'))
  }
  return chunks.join('\n')
}

async function auditRecoveryCases(browser) {
  let passed = 0
  const requireState = (condition, message) => {
    if (!condition) throw new Error(message)
  }
  const run = async (name, authenticated, test) => {
    const context = await createContext(browser, 'light', {
      width: 1440,
      height: 1000
    })
    const label = `functional-${name}`
    try {
      const user = authenticated ? await loginContext(context) : null
      await seedClientState(context, 'light', user)
      const page = await context.newPage()
      page.on('pageerror', (error) =>
        failures.push({ label, type: 'page-error', message: error.message })
      )
      // 下列 HTTP 故障是测试主动注入；页面不得因此丢失会话、编辑上下文或伪造状态。
      await test(context, page, requireState)
      await captureScreenshot(page, {
        path: path.join(outDir, 'screenshots', `${label}.png`)
      })
      observations.push({ label, passed: true })
      passed += 1
    } catch (error) {
      failures.push({
        label,
        type: 'recovery-contract',
        message: error.message
      })
    } finally {
      await context.close()
    }
  }

  await run('session-503-retry', true, async (context, page, check) => {
    let attempts = 0
    await context.route(/\/api\/user\/self(?:[/?].*)?$/, async (route) => {
      attempts += 1
      if (attempts === 1) {
        await route.fulfill({
          status: 503,
          contentType: 'application/json',
          body: JSON.stringify({
            success: false,
            message: 'Temporary session check failure'
          })
        })
      } else await route.continue()
    })
    await page.goto(`${baseURL}/channels`, { waitUntil: 'domcontentloaded' })
    const retry = page.getByRole('button', { name: 'Retry', exact: true })
    await retry.waitFor({ state: 'visible', timeout: 20000 })
    check(
      new URL(page.url()).pathname === '/channels',
      '会话校验故障不应跳回登录'
    )
    await retry.click()
    await page
      .locator('[data-ui="data-table-page"]')
      .waitFor({ state: 'visible', timeout: 20000 })
    check(
      attempts >= 2 && !page.url().includes('/sign-in'),
      '重试后应恢复原页面及登录状态'
    )
  })

  await run('query-500-keeps-page', true, async (context, page, check) => {
    let attempts = 0
    await context.route(/\/api\/channel(?:[/?].*)?$/, async (route) => {
      attempts += 1
      await route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({
          success: false,
          message: 'Temporary channel list failure'
        })
      })
    })
    await page.goto(`${baseURL}/channels`, { waitUntil: 'domcontentloaded' })
    const deadline = Date.now() + 30000
    while (attempts < 5 && Date.now() < deadline) await sleep(100)
    await sleep(500)
    check(attempts >= 5, '没有覆盖查询重试耗尽后的状态')
    check(
      new URL(page.url()).pathname === '/channels',
      '列表错误不应替换为全局错误页'
    )
  })

  await run(
    'setup-check-retries-after-reload',
    false,
    async (context, page, check) => {
      let attempts = 0
      await context.route(/\/api\/setup(?:[/?].*)?$/, async (route) => {
        attempts += 1
        if (attempts === 1)
          await route.fulfill({
            status: 503,
            contentType: 'application/json',
            body: JSON.stringify({
              success: false,
              message: 'Temporary setup check failure'
            })
          })
        else await route.continue()
      })
      await page.goto(`${baseURL}/about`, { waitUntil: 'domcontentloaded' })
      await waitForSurface(page)
      await page.reload({ waitUntil: 'domcontentloaded' })
      await waitForSurface(page)
      check(attempts >= 2, '初始化检查失败不能永久缓存为已完成')
    }
  )

  await run(
    'home-status-and-entry-contract',
    false,
    async (context, page, check) => {
      let unavailable = false
      await context.route(/\/api\/status(?:[/?].*)?$/, async (route) => {
        await route.fulfill({
          status: unavailable ? 503 : 200,
          contentType: 'application/json',
          body: JSON.stringify(
            unavailable
              ? { success: false }
              : {
                  success: true,
                  data: {
                    system_name: 'QA Gateway',
                    version: 'qa-current',
                    server_address: 'https://gateway.example.test/api',
                    start_time: Math.floor(Date.now() / 1000) - 60,
                    register_enabled: false,
                    password_login_enabled: true
                  }
                }
          )
        })
      })
      await page.goto(`${baseURL}/`, { waitUntil: 'domcontentloaded' })
      await page
        .locator('.snowapi-deeix-home')
        .waitFor({ state: 'visible', timeout: 20000 })
      check(
        (await page.locator('a[href="/sign-up"]').count()) === 0,
        '关闭注册时不应显示注册入口'
      )
      const home = await page.locator('.snowapi-deeix-home').innerText()
      check(home.includes('QA Gateway'), '首页应使用配置的站点名称')
      check(!/184 QPS|99\.91%|fallback stream/.test(home), '首页不得捏造实时指标')
      check(await page.locator('canvas').count() > 0, 'Snowflake 首页画布应存在')
      check(await page.locator('a[href="https://github.com/QuantumNous/new-api"]').count() > 0, '保留可见 New API 来源链接')
      check(await page.locator('a[href="/sign-in"]').count() > 0, '首页应保留登录入口')
      unavailable = true
      await page.reload({ waitUntil: 'domcontentloaded' })
      await page.locator('.snowapi-deeix-home').waitFor({ state: 'visible', timeout: 20000 })
      check(
        new URL(page.url()).pathname === '/' && (await page.locator('a[href="/sign-up"]').count()) === 0,
        '状态接口故障应保留首页且不得显示未经确认的注册入口'
      )
    }
  )
  return passed
}

const protectedSettingsPaths = ['/system-settings', '/system-settings/site', '/system-settings/billing/model-pricing']
const deniedMenus = ['/channels','/users','/subscriptions', ...protectedSettingsPaths,'/group-settings']
const deniedRoutes = ['/channels', ...protectedSettingsPaths, '/group-settings']
const roleCaseCount = deniedMenus.length + deniedRoutes.length

async function auditUserRoles(browser) {
  const rootContext = await createContext(browser, 'light', {width:1440,height:1000})
  const userContext = await createContext(browser, 'light', {width:1440,height:1000})
  let passed = 0
  try {
    const rootUser = await loginContext(rootContext)
    const headers = {'New-Api-User': String(rootUser.id)}
    const readerName = 'snow_ui_role_reader'
    const readerPassword = 'QaReader123!'
    const created = await readJson(await rootContext.request.post(`${baseURL}/api/user/`, {headers, data:{username:readerName,password:readerPassword,role:1,group:'default'}}))
    if (!created.success) throw new Error('Unable to create isolated role-check account')
    const reader = await loginContext(userContext, {username:readerName,password:readerPassword})
    if (reader.role !== 1) throw new Error('Role-check login failed')
    await seedClientState(userContext, 'light', reader)
    const page = await userContext.newPage()
    attachDiagnostics(page, 'ordinary-user-roles')
    await page.goto(`${baseURL}/wallet`, {waitUntil:'domcontentloaded'})
    await waitForSurface(page)
    for (const href of deniedMenus) {
      if (await page.locator(`.snowapi-astryx-side-nav a[href="${href}"]`).count()) failures.push({label:'ordinary-user-roles',type:'privileged-menu-visible',href})
      else passed += 1
    }
    for (const route of deniedRoutes) {
      await page.goto(`${baseURL}${route}`, {waitUntil:'domcontentloaded'})
      await waitForSurface(page)
      if (normalizePathname(new URL(page.url()).pathname) !== '/403') failures.push({label:'ordinary-user-roles',type:'privileged-route-accessible',route})
      else passed += 1
    }
    observations.push({type:'role-checks',passed,total:roleCaseCount})
    await page.close()
  } finally {
    await userContext.close()
    await rootContext.close()
  }
  return passed
}

async function main() {
  let server = null
  let browser = null
  try {
    server = await startBackend('secondary-surfaces')
    browser = await chromium.launch({ headless: true, executablePath: process.env.QA_BROWSER_EXECUTABLE || undefined })
    await setupRoot(browser)

    for (const theme of themes) {
      for (const [viewportName, viewport] of viewports) {
        const publicContext = await createContext(browser, theme, viewport)
        await seedClientState(publicContext, theme)
        for (const testCase of publicCases) {
          await auditPage(publicContext, testCase, theme, viewportName, false)
        }
        await publicContext.close()

        const authContext = await createContext(browser, theme, viewport)
        const user = await loginContext(authContext)
        await seedClientState(authContext, theme, user)
        for (const testCase of authenticatedCases) {
          await auditPage(authContext, testCase, theme, viewportName, true)
        }
        await authContext.close()
      }
    }

    const roleCasesPassed = await auditUserRoles(browser)
    const recoveryCasesPassed = await auditRecoveryCases(browser)

    const summary = {
      roleCases: roleCaseCount,
      roleCasesPassed,
      recoveryCases: 4,
      recoveryCasesPassed,
      passed: failures.length === 0,
      publicCases: publicCases.length,
      authenticatedCases: authenticatedCases.length,
      themes: themes.length,
      viewports: viewports.length,
      totalAudits:
        (publicCases.length + authenticatedCases.length) *
        themes.length *
        viewports.length,
      failures: failures.length,
      consoleErrors: consoleErrors.length,
      pageErrors: pageErrors.length,
    }
    fs.writeFileSync(
      path.join(outDir, 'observations.json'),
      JSON.stringify(observations, null, 2)
    )
    fs.writeFileSync(
      path.join(outDir, 'failures.json'),
      JSON.stringify(failures, null, 2)
    )
    fs.writeFileSync(
      path.join(outDir, 'summary.json'),
      JSON.stringify(summary, null, 2)
    )
    fs.writeFileSync(
      path.join(outDir, 'summary.txt'),
      [
        `passed=${summary.passed}`,
        `publicCases=${summary.publicCases}`,
        `authenticatedCases=${summary.authenticatedCases}`,
        `themes=${summary.themes}`,
        `viewports=${summary.viewports}`,
        `totalAudits=${summary.totalAudits}`,
        `recoveryCasesPassed=${summary.recoveryCasesPassed}/${summary.recoveryCases}`,
        `failures=${summary.failures}`,
        `consoleErrors=${summary.consoleErrors}`,
        `pageErrors=${summary.pageErrors}`,
      ].join('\n') + '\n'
    )

    const text = artifactText()
    for (const forbidden of [password, sessionSecret]) {
      if (text.includes(forbidden)) {
        throw new Error('QA artifact contains a forbidden test credential')
      }
    }

    if (failures.length > 0) {
      throw new Error(`Secondary Surfaces gate found ${failures.length} failure(s)`)
    }
  } catch (error) {
    const failure = {
      message: error instanceof Error ? error.message : String(error),
      stack: error instanceof Error ? error.stack : undefined,
    }
    fs.writeFileSync(
      path.join(outDir, 'failure.json'),
      JSON.stringify(failure, null, 2)
    )
    throw error
  } finally {
    if (browser) await browser.close().catch(() => {})
    if (server) await stopBackend(server).catch(() => {})
  }
}

await main()
