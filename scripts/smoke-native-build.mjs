import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const temp = await mkdtemp(join(tmpdir(), 'lexikite-native-'))
const windows = process.platform === 'win32'
const suffix = windows ? '.exe' : ''
const children = []
async function address() {
  const server = createServer().listen(0, '127.0.0.1')
  await once(server, 'listening')
  const port = server.address().port
  await new Promise((done, fail) => server.close(err => err ? fail(err) : done()))
  return '127.0.0.1:' + port
}
function launch(name, args, env) {
  const child = spawn(resolve('bin', name + suffix), args, {
    env: { ...process.env, ...env },
    stdio: ['ignore', 'inherit', 'inherit'],
    windowsHide: true,
  })
  const state = { child, error: null, closed: new Promise(resolve => child.once('close', resolve)) }
  child.on('error', error => { state.error = error })
  children.push(state)
  return state
}
async function ready(state, url) {
  for (let i = 0; i < 120; i++) {
    if (state.error) throw state.error
    if (state.child.exitCode !== null || state.child.signalCode !== null) {
      throw new Error('Process exited before becoming ready: ' + url)
    }
    const response = await fetch(url, { signal: AbortSignal.timeout(700) }).catch(() => null)
    if (response?.ok) return response
    await sleep(250)
  }
  throw new Error('Timed out waiting for ' + url)
}
try {
  const speechAddress = await address()
  const speechURL = 'http://' + speechAddress
  const worker = launch('wordy-tts',
    ['--addr', speechAddress, '--models', resolve('data/models/kokoro-multi-lang-v1_0')],
    windows ? {} : { LD_LIBRARY_PATH: resolve('bin') })
  const speech = await (await ready(worker, speechURL + '/health')).json()
  assert.equal(speech.ready, true)
  assert.equal(speech.provider, 'go-sherpa')
  assert.equal(speech.model, 'kokoro-1.0')

  const apiAddress = await address()
  const apiURL = 'http://' + apiAddress
  const api = launch('wordy', [], {
    WORDY_DATA_DIR: temp,
    WORDY_LISTEN_ADDR: apiAddress,
    WORDY_TTS_URL: speechURL,
    WORDY_TTS_PROVIDER: 'go',
    WORDY_AUDIO_FORMAT: 'wav',
  })
  assert.equal((await (await ready(api, apiURL + '/api/ready')).json()).status, 'ready')
  const response = await fetch(apiURL + '/', { signal: AbortSignal.timeout(5000) })
  assert.equal(response.status, 200)
  assert.match(await response.text(), /<html\b/i)
  console.log('API ready, web page served, Kokoro loaded through native sherpa/ONNX Runtime.')
} finally {
  for (const { child, closed } of children.reverse()) {
    child.kill()
    const ended = await Promise.race([closed.then(() => true), sleep(3000, false, { ref: false })])
    if (!ended) {
      child.kill('SIGKILL')
      await closed
    }
  }
  await rm(temp, { recursive: true, force: true })
}
