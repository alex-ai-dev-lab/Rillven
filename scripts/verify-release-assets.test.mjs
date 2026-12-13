import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import { releaseMetadata } from './release-metadata.mjs'
import { releaseIdentity, verifyReleaseAssets } from './verify-release-assets.mjs'

const sha = 'a'.repeat(40)
const runId = '9007199254740993'
const manifest = 'CHECKSUMS.txt'

function checksums(dir) {
  const rows = fs.readdirSync(dir).filter(name => name !== manifest).sort().map(name => {
    const hash = createHash('sha256').update(fs.readFileSync(path.join(dir, name))).digest('hex')
    return `${hash}  ./${name}\n`
  })
  fs.writeFileSync(path.join(dir, manifest), rows.join(''))
}

function fixture(t, { ref = 'refs/heads/main', version = 'v1.7.0', imageTag } = {}) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'release fixture-'))
  t.after(() => fs.rmSync(root, { recursive: true, force: true }))
  const dir = path.join(root, 'release-assets')
  fs.mkdirSync(dir)
  fs.writeFileSync(path.join(root, 'VERSION'), version + '\n')
  const meta = releaseMetadata({ sha, ref, version, runId, imageTag })
  const env = {
    GITHUB_SHA: sha, GITHUB_REF: ref, GITHUB_RUN_ID: runId, GITHUB_REPOSITORY: 'fixture/local',
    RELEASE_TAG: meta.release_tag, RELEASE_NAME: meta.release_name, PRODUCT_VERSION: version,
    IMAGE: meta.image, PRERELEASE: meta.prerelease, MAKE_LATEST: meta.make_latest,
    RUNNER_TEMP: root, GITHUB_STEP_SUMMARY: path.join(root, 'summary'),
  }
  const identity = releaseIdentity(env, version)
  const file = name => path.join(dir, name)
  function put(name, value) {
    fs.writeFileSync(file(name), typeof value === 'string' ? value : JSON.stringify(value))
  }
  const info = {
    source_commit: sha, image: meta.image, product_version: version, actions_run: runId,
    distribution: 'github-releases', architectures: ['arm64', 'amd64'],
  }
  put('build-info.json', info)
  for (const arch of info.architectures) {
    put(`rillven-${meta.tag}-linux-${arch}.tar.gz`, 'synthetic ' + arch)
    put(`image-linux-${arch}.json`, [{
      Os: 'linux', Architecture: arch, Id: 'example-' + arch,
      Config: { Labels: { 'org.opencontainers.image.revision': sha, 'org.opencontainers.image.version': version } },
    }])
  }
  put('default.env.example', `# RILLVEN_IMAGE=other\nRILLVEN_IMAGE=${meta.image}\n`)
  for (const name of ['RELEASE_NOTES.md', 'compose.yaml', 'docker-compose.yml',
    'qa-databases.tar.gz', 'qa-secondary-surfaces.tar.gz', 'qa-settings-wave2.tar.gz']) put(name, name)
  checksums(dir)
  return { root, dir, env, file, put, info, identity, verify: opts => verifyReleaseAssets(dir, identity, opts) }
}

test('产品、候选、源码包和自定义标签都沿用生产者命名', async t => {
  for (const opts of [
    { ref: 'refs/tags/rillven-v1.7.0' },
    { ref: 'refs/tags/rillven-v1.7.0-rc.2', version: 'v1.7.0-rc.2' },
    {}, { ref: 'refs/heads/qa', imageTag: '_RC-linux-1.2' }, { imageTag: 'abc'.padEnd(128, 'x') },
  ]) assert.match(await fixture(t, opts).verify(), /^[a-f0-9]{64}$/)
})

test('发布来源和类型缺失或冲突时拒绝', t => {
  const { env } = fixture(t)
  for (const key of ['GITHUB_SHA', 'GITHUB_REF', 'GITHUB_RUN_ID', 'IMAGE', 'PRODUCT_VERSION',
    'RELEASE_TAG', 'PRERELEASE', 'MAKE_LATEST']) {
    assert.throws(() => releaseIdentity({ ...env, [key]: undefined }, 'v1.7.0'), key)
  }
  for (const tag of ['rillven-source-x.lock', 'rillven-source-x.', 'rillven-source-x..y']) {
    assert.throws(() => releaseIdentity({ ...env, RELEASE_TAG: tag }, 'v1.7.0'))
  }
  assert.throws(() => releaseIdentity({ ...env, MAKE_LATEST: 'true' }, 'v1.7.0'))
  assert.throws(() => releaseIdentity(env, 'v1.7.1'))
})

test('缺件、空件、残留文件和清单增删改均不能通过', async t => {
  const { dir, file, verify, put } = fixture(t)
  for (const name of fs.readdirSync(dir)) {
    const bytes = fs.readFileSync(file(name))
    fs.unlinkSync(file(name))
    await assert.rejects(verify(), /缺少附件/)
    put(name, '')
    await assert.rejects(verify(), /非空普通文件/)
    fs.writeFileSync(file(name), bytes)
  }
  const original = fs.readFileSync(file(manifest), 'utf8')
  const lines = original.split('\n')
  for (const text of [lines.slice(1).join('\n'), original + lines[0] + '\n',
    original.replace('./', ''), original.replace('compose.yaml', 'other.yml')]) {
    put(manifest, text)
    await assert.rejects(verify(), /清单/)
  }
  put(manifest, original)
  put('RELEASE_NOTES.md', 'different')
  await assert.rejects(verify(), /摘要/)
  if (process.platform !== 'win32') {
    fs.unlinkSync(file('RELEASE_NOTES.md'))
    fs.symlinkSync('compose.yaml', file('RELEASE_NOTES.md'))
    await assert.rejects(verify(), /非空普通文件/)
    fs.unlinkSync(file('RELEASE_NOTES.md'))
    put('RELEASE_NOTES.md', 'RELEASE_NOTES.md')
  }
  put('stale.txt', 'old')
  await assert.rejects(verify(), /额外/)
})

test('清单即使重新生成，也不能掩盖元数据、平台或镜像固定值错误', async t => {
  const { dir, file, put, info, verify } = fixture(t)
  for (const patch of [
    { source_commit: 'c'.repeat(40) }, { image: 'rillven:other' }, { product_version: 'v1.7.1' },
    { distribution: 'other' }, { actions_run: '2' }, { actions_run: 2 },
    { architectures: ['amd64', 'amd64'] }, { architectures: ['amd64', 'arm64', 'other'] },
  ]) {
    put('build-info.json', { ...info, ...patch })
    checksums(dir)
    await assert.rejects(verify(), /构建|渠道/)
  }
  put('build-info.json', info)
  const name = 'image-linux-arm64.json'
  const [image] = JSON.parse(fs.readFileSync(file(name), 'utf8'))
  for (const value of [[], [image, image], [{ ...image, Os: 'windows' }],
    [{ ...image, Architecture: 'amd64' }], [{ ...image, Config: {} }], 'not-json']) {
    put(name, value)
    checksums(dir)
    await assert.rejects(verify(), /平台|镜像|JSON/)
  }
  put(name, [image])
  for (const pin of ['# RILLVEN_IMAGE=' + info.image, 'RILLVEN_IMAGE=rillven:edge',
    `RILLVEN_IMAGE=${info.image}\n export RILLVEN_IMAGE=other`]) {
    put('default.env.example', pin)
    checksums(dir)
    await assert.rejects(verify(), /环境模板/)
  }
})

test('草稿必须匹配本地清单；已发布只验证原运行及同一发布身份', async t => {
  const { put, info, dir, verify } = fixture(t)
  const match = await verify()
  put('qa-databases.tar.gz', 'different but internally consistent')
  checksums(dir)
  await assert.rejects(verify({ match }), /草稿/)
  put('build-info.json', { ...info, actions_run: '1' })
  checksums(dir)
  await verify({ published: true })
  await assert.rejects(verify(), /编号/)
  put('build-info.json', { ...info, source_commit: 'b'.repeat(40) })
  checksums(dir)
  await assert.rejects(verify({ published: true }), /构建信息/)
})

// 和发布任务一样使用 Linux、bash、jq。命令目录不含真实 gh 或网络客户端。
test('本地发布替身：校验先于查询，公开只读，拒绝不明确的状态', { skip: process.platform !== 'linux' }, t => {
  const { root, dir, env } = fixture(t)
  for (const name of ['bin', 'scripts']) fs.mkdirSync(path.join(root, name))
  for (const name of ['release-metadata.mjs', 'verify-release-assets.mjs', 'publish-release.sh']) {
    fs.copyFileSync(new URL(name, import.meta.url), path.join(root, 'scripts', name))
  }
  const bin = path.join(root, 'bin')
  fs.symlinkSync(process.execPath, path.join(bin, 'node'))
  for (const name of ['cp', 'jq', 'mktemp']) fs.symlinkSync('/usr/bin/' + name, path.join(bin, name))
  fs.writeFileSync(path.join(bin, 'gh'), `#!/bin/bash
set -eu
echo "$1 $2" >> trace
case "$1 $2" in
  'api --paginate')
    case "$SCENARIO" in
      malformed) echo '[]' ;;
      unknown) printf '[[{"tag_name":"%s"}]]' "$RELEASE_TAG" ;;
      draft-changed) if [[ -f observed ]]; then printf '[[{"tag_name":"%s","draft":false}]]' "$RELEASE_TAG"; exit; fi
        : > observed
        printf '[[{"tag_name":"%s","draft":true}]]' "$RELEASE_TAG" ;;
      new) if [[ ! -f created ]]; then echo '[[]]'; exit; fi ;&
      draft*) printf '[[{"tag_name":"%s","draft":true}]]' "$RELEASE_TAG" ;;
      *) printf '[[{"tag_name":"%s","draft":false}]]' "$RELEASE_TAG" ;;
    esac ;;
  'api repos/'*)
    if [[ "$SCENARIO" == missing ]]; then echo '[]'; exit; fi
    printf '[{"ref":"refs/tags/%s","object":{"type":"commit","sha":"%s"}}]' "$RELEASE_TAG" "$GITHUB_SHA" ;;
  'release create') : > created ;;
  'release upload'|'release edit') ;;
  'release download') cp -R remote/. "$7/" ;;
  *) exit 9 ;;
esac
`, { mode: 0o755 })
  const remote = path.join(root, 'remote')
  fs.cpSync(dir, remote, { recursive: true })
  function run(scenario, success, writes) {
    const trace = path.join(root, 'trace')
    fs.writeFileSync(trace, '')
    const result = spawnSync('/bin/bash', ['scripts/publish-release.sh'], {
      cwd: root, encoding: 'utf8', timeout: 10000,
      env: { ...env, PATH: bin, HOME: root, SCENARIO: scenario },
    })
    assert.ifError(result.error)
    assert.equal(result.status === 0, success, scenario + ': ' + result.stderr)
    const calls = fs.readFileSync(trace, 'utf8').trim().split('\n').filter(Boolean)
    assert.deepEqual(calls.filter(line => /api --method|release (create|upload|edit)/.test(line)), writes)
    return calls
  }
  run('draft-changed', false, [])
  run('new', true, ['release create', 'release upload', 'release edit'])
  run('draft', true, ['release upload', 'release edit'])
  for (const mode of ['missing', 'malformed', 'unknown']) run(mode, false, [])
  fs.writeFileSync(path.join(remote, 'RELEASE_NOTES.md'), 'other run')
  checksums(remote)
  run('draft-different', false, ['release upload'])
  assert.ok(run('published', true, []).includes('release download'))
  fs.unlinkSync(path.join(dir, 'qa-databases.tar.gz'))
  assert.deepEqual(run('local-missing', false, []), [])
})
