import { createHash } from 'node:crypto'
import { createReadStream, realpathSync } from 'node:fs'
import { lstat, readFile, readdir } from 'node:fs/promises'
import path from 'node:path'
import { pathToFileURL } from 'node:url'
import { releaseMetadata } from './release-metadata.mjs'

const platforms = ['amd64', 'arm64']
const manifest = 'CHECKSUMS.txt'

function check(ok, message) {
  if (!ok) throw new Error(message)
}

// 复用生成发布身份的约束，不把包内自行声明的版本或提交当成预期值。
export function releaseIdentity(env, version) {
  const { GITHUB_SHA: sha, GITHUB_REF: ref, GITHUB_RUN_ID: runId, IMAGE: image } = env
  check(/^refs\/(heads|tags)\/.+/.test(ref) && !/\s/.test(ref), '缺少有效源码引用')
  check(image?.startsWith('rillven:'), '缺少有效镜像名')
  const source = ref.startsWith('refs/heads/')
  const meta = releaseMetadata({
    sha, ref, runId, version,
    imageTag: source ? image.slice('rillven:'.length) : undefined,
    releaseTag: source ? env.RELEASE_TAG : undefined,
  })
  check(meta.release_tag === env.RELEASE_TAG && !/\.\.|\.$|\.lock$/.test(meta.release_tag), '发布标签与来源不符')
  check(meta.image === image && meta.product_version === env.PRODUCT_VERSION, '产品版本或镜像名不符')
  check(meta.make_latest === env.MAKE_LATEST && meta.prerelease === env.PRERELEASE, '发布类型不符')
  return { sha, runId, image, version, tag: meta.tag }
}

async function digest(file) {
  const hash = createHash('sha256')
  for await (const chunk of createReadStream(file)) hash.update(chunk)
  return hash.digest('hex')
}

export async function verifyReleaseAssets(directory, identity, { published = false, match } = {}) {
  const { sha, runId, image, version, tag } = identity
  const names = [
    'compose.yaml', 'docker-compose.yml', 'default.env.example', 'RELEASE_NOTES.md', 'build-info.json',
    'qa-databases.tar.gz', 'qa-secondary-surfaces.tar.gz', 'qa-settings-wave2.tar.gz',
    ...platforms.flatMap(arch => [`rillven-${tag}-linux-${arch}.tar.gz`, `image-linux-${arch}.json`]),
  ]
  const file = name => path.join(directory, name)
  check((await lstat(directory)).isDirectory(), '发布目录无效')
  const entries = new Set(await readdir(directory))
  for (const name of [...names, manifest]) {
    check(entries.delete(name), `缺少附件：${name}`)
    const stat = await lstat(file(name))
    check(stat.isFile() && stat.size > 0, `不是非空普通文件：${name}`)
    if (name === manifest || name.endsWith('.json') || name.endsWith('.example')) {
      check(stat.size <= 8 * 1024 * 1024, `元数据过大：${name}`)
    }
  }
  check(entries.size === 0, '发布目录含额外文件')

  // 只接受打包步骤生成的 GNU SHA256 格式。读取路径来自预期集合，而不是清单文本。
  const raw = await readFile(file(manifest))
  const fingerprint = createHash('sha256').update(raw).digest('hex')
  if (match !== undefined) check(fingerprint === match, '草稿下载清单与本地不一致')
  const hashes = new Map()
  for (const line of raw.toString('utf8').replace(/\n$/, '').split('\n')) {
    const row = /^([0-9a-f]{64})  \.\/([^/]+)$/.exec(line)
    check(row && names.includes(row[2]) && !hashes.has(row[2]), '校验清单格式、文件名或唯一性不符')
    hashes.set(row[2], row[1])
  }
  check(hashes.size === names.length, '校验清单不完整')
  for (const name of names) {
    check(await digest(file(name)) === hashes.get(name), `附件摘要不符：${name}`)
  }

  async function json(name) {
    try {
      return JSON.parse(await readFile(file(name), 'utf8'))
    } catch {
      throw new Error(`无法读取 JSON：${name}`)
    }
  }
  const info = await json('build-info.json')
  check(info?.source_commit === sha && info.product_version === version && info.image === image,
    '构建信息的提交、产品版本或镜像名不符')
  check(typeof info.actions_run === 'string' && /^[1-9][0-9]*$/.test(info.actions_run) &&
    (published || info.actions_run === runId), '构建运行编号不符')
  check(info.distribution === 'github-releases' && Array.isArray(info.architectures) &&
    info.architectures.length === platforms.length && platforms.every(arch => info.architectures.includes(arch)),
    '分发渠道或架构集合不符')
  for (const arch of platforms) {
    const inspect = await json(`image-linux-${arch}.json`)
    check(Array.isArray(inspect) && inspect.length === 1 && inspect[0]?.Os === 'linux' &&
      inspect[0].Architecture === arch, `平台描述不符：linux/${arch}`)
    const labels = inspect[0].Config?.Labels
    check(labels?.['org.opencontainers.image.revision'] === sha &&
      labels['org.opencontainers.image.version'] === version, `镜像版本或提交不符：linux/${arch}`)
  }
  const pins = (await readFile(file('default.env.example'), 'utf8')).split(/\r?\n/)
    .map(line => line.trim()).filter(line => /^(?:export\s+)?RILLVEN_IMAGE\s*=/.test(line))
  check(pins.length === 1 && pins[0] === `RILLVEN_IMAGE=${image}`, '环境模板未唯一固定发布镜像')
  return fingerprint
}

if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  try {
    const [directory, mode, match, ...rest] = process.argv.slice(2)
    check(directory && !rest.length && (
      mode === undefined || (mode === '--published' && match === undefined) ||
      (mode === '--match' && /^[a-f0-9]{64}$/.test(match))
    ), '用法：node scripts/verify-release-assets.mjs <目录> [--published | --match <清单摘要>]')
    const identity = releaseIdentity(process.env, (await readFile('VERSION', 'utf8')).trim())
    console.log(await verifyReleaseAssets(directory, identity, { published: mode === '--published', match }))
  } catch (error) {
    console.error('发布校验失败：', error.message)
    process.exitCode = 1
  }
}
