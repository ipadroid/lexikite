import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { cp, mkdir, readFile, readdir, writeFile } from 'node:fs/promises'
import { basename, join, resolve, sep } from 'node:path'

const win = process.platform === 'win32'
const name = process.argv[2]
const version = (await readFile('VERSION', 'utf8')).trim()
const pkg = JSON.parse(await readFile('package.json', 'utf8'))
const os = { darwin: 'macos', linux: 'linux', win32: 'windows' }[process.platform]
assert.match(version, /^\d+\.\d+\.\d+$/)
assert.equal(pkg.version, version, 'package.json must match VERSION')
assert.ok(os && process.arch === 'x64', 'unsupported release platform')
assert.equal(name, 'LexiKite-' + version + '-' + os + '-amd64')
const stageRoot = resolve('release/stage')
await mkdir(stageRoot, { recursive: true })
const target = join(stageRoot, name)
await mkdir(target) // Never reuse a populated staging directory.

const binary = win ? 'lexikite.exe' : 'lexikite'
const env = { ...process.env, CGO_ENABLED: '0' }
const go = (args) => execFileSync('go', args, { encoding: 'utf8', env })
execFileSync('go', ['build', '-trimpath', '-ldflags', '-s -w -X main.releaseVersion=' + version,
  '-o', join(target, binary), './cmd/api'], { stdio: 'inherit', env })
await cp('dist', join(target, 'dist'), { recursive: true, errorOnExist: true, force: false })
for (const file of ['LICENSE', 'THIRD_PARTY_NOTICES.md', 'VERSION', 'go.mod', 'go.sum', 'package-lock.json']) {
  await cp(file, join(target, file))
}
await cp('docs/distribution/QUICKSTART.md', join(target, 'START.md'))
await cp('src/sounds/README.md', join(target, 'SOUND_ATTRIBUTION.md'))
if (win) {
  await writeFile(join(target, 'start.cmd'), '@echo off\r\ncd /d "%~dp0"\r\nlexikite.exe %*\r\n')
} else {
  await writeFile(join(target, 'start.sh'), '#!/bin/sh\nset -eu\ncd "$(dirname "$0")"\nexec ./lexikite "$@"\n', { mode: 0o755 })
}

const notices = join(target, 'licenses')
await mkdir(notices)
const licenseNames = /^(?:licen[cs]e|copying|notice|copyright|patents|unlicense)(?:$|[._ -])/i
const manifest = []
async function copyNotices(kind, id, directory, label) {
  const safe = id.replace(/[^a-zA-Z0-9_.@-]/g, '_')
  const output = join(notices, kind + '-' + safe)
  const files = (await readdir(directory, { withFileTypes: true }))
    .filter(d => d.isFile() && licenseNames.test(d.name)).map(d => d.name).sort()
  assert.ok(files.length, 'Missing license file: ' + kind + ' ' + id)
  await mkdir(output)
  for (const file of files) await cp(join(directory, file), join(output, file))
  manifest.push(kind + ' ' + label + ' → ' + basename(output))
}
const goVersion = go(['env', 'GOVERSION']).trim()
await copyNotices('go', 'stdlib-' + goVersion, go(['env', 'GOROOT']).trim(), 'standard library ' + goVersion)
const toolchainVendor = join(go(['env', 'GOROOT']).trim(), 'src', 'vendor', 'golang.org', 'x')
for (const dep of ['crypto', 'net', 'sys', 'text']) {
  await copyNotices('go', 'stdlib-vendor-' + dep, join(toolchainVendor, dep), 'toolchain-vendored golang.org/x/' + dep)
}
const modules = new Set(go(['list', '-deps', '-f', '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}', './cmd/api'])
  .split(/\r?\n/).filter(Boolean))
for (const m of [...modules].sort()) {
  const [path, revision, dir] = m.split('|')
  assert.ok(dir && revision && !path.includes('sherpa-onnx'), 'Unexpected Go module in core binary: ' + m)
  await copyNotices('go', path + '@' + revision, dir, path + '@' + revision)
}
const lock = JSON.parse(await readFile('package-lock.json', 'utf8'))
for (const [path, dep] of Object.entries(lock.packages).sort()) {
  if (!path || dep.dev) continue
  assert.match(path, /^node_modules\//)
  const npmRoot = resolve('node_modules')
  const dir = resolve(path)
  assert.ok(dir.startsWith(npmRoot + sep))
  const label = path.slice('node_modules/'.length) + '@' + dep.version
  await copyNotices('npm', label, dir, label + ' [' + (dep.license ?? 'see bundled text') + ']')
}
await copyNotices('npm', 'vite-build-runtime', resolve('node_modules/vite'), 'Vite build-time helper ' + (await readFile('node_modules/vite/package.json', 'utf8').then(JSON.parse)).version)
await writeFile(join(notices, 'MANIFEST.txt'), manifest.join('\n') + '\n')
console.log('Staged core release without models, dictionaries, native speech libraries, or user data.')
