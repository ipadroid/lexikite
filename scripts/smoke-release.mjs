import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, readFile, readdir, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as wait } from 'node:timers/promises'

const root = resolve(process.argv[2])
const windows = process.platform === 'win32'
const exe = join(root, windows ? 'lexikite.exe' : 'lexikite')
const expected = ['LICENSE', 'SOUND_ATTRIBUTION.md', 'START.md', 'THIRD_PARTY_NOTICES.md', 'VERSION', 'dist',
  'go.mod', 'go.sum', 'licenses', 'package-lock.json',
  windows ? 'lexikite.exe' : 'lexikite', windows ? 'start.cmd' : 'start.sh'].sort()
assert.deepEqual((await readdir(root)).sort(), expected)
async function checkTree(path) {
  for (const file of await readdir(path, { withFileTypes: true })) {
    assert.ok(file.isFile() || file.isDirectory(), 'unexpected archive entry: ' + file.name)
    assert.doesNotMatch(file.name, /^(?:data|models|node_modules|\.env(?:\..*)?)$|\.(?:onnx|gguf|dylib|dll|sqlite[0-9]*|db|pem|p12)$/i)
    if (file.isDirectory()) await checkTree(join(path, file.name))
  }
}
await checkTree(join(root, 'dist'))
assert.ok((await readFile(join(root, 'licenses', 'MANIFEST.txt'), 'utf8')).includes('standard library'))
const version = (await readFile(join(root, 'VERSION'), 'utf8')).trim()
assert.equal(execFileSync(exe, ['--version'], { cwd: root, encoding: 'utf8' }).trim(), 'LexiKite ' + version)
const portSocket = createServer().listen(0, '127.0.0.1')
await once(portSocket, 'listening')
const addr = '127.0.0.1:' + portSocket.address().port
await new Promise((done, fail) => portSocket.close(err => err ? fail(err) : done()))
const data = await mkdtemp(join(tmpdir(), 'LexiKite release '))
const env = { ...process.env, WORDY_LISTEN_ADDR: addr, WORDY_DATA_DIR: data, WORDY_AUDIO_FORMAT: 'wav' }
const child = windows
  ? spawn('cmd.exe', ['/d', '/c', 'start.cmd'], { cwd: root, env, stdio: 'inherit', windowsHide: true })
  : spawn(join(root, 'start.sh'), [], { cwd: data, env, stdio: 'inherit' })
let error
child.on('error', e => { error = e })
const closed = new Promise(done => child.once('close', done))
try {
  const url = 'http://' + addr
  let status
  for (let i = 0; i < 100; i++) {
    if (error || child.exitCode !== null) throw error || new Error('Released binary exited before readiness')
    status = await fetch(url + '/api/ready', { signal: AbortSignal.timeout(1000) }).catch(() => null)
    if (status?.ok) break
    await wait(250)
  }
  assert.equal(status?.status, 200)
  assert.equal((await status.json()).status, 'ready')
  const landing = await fetch(url + '/', { signal: AbortSignal.timeout(5000) })
  assert.equal(landing.status, 200)
  assert.match(await landing.text(), /<html\b/i)
  const auth = await fetch(url + '/api/auth/status', { signal: AbortSignal.timeout(5000) })
  assert.equal(auth.status, 200)
  assert.equal(typeof await auth.json(), 'object')
  console.log('Verified extracted launcher, version, fresh SQLite, web page and auth API.')
} finally {
  if (child.pid && child.exitCode === null) {
    if (windows) {
      try { execFileSync('taskkill', ['/PID', String(child.pid), '/T', '/F']) } catch { child.kill() }
    } else child.kill()
  }
  if (!(await Promise.race([closed.then(() => true), wait(5000, false, { ref: false })]))) {
    child.kill('SIGKILL')
    await closed
  }
  await rm(data, { recursive: true, force: true, maxRetries: 4, retryDelay: 200 })
}
