import assert from 'node:assert/strict'
import {mkdir,writeFile} from 'node:fs/promises'
const endpoint=process.env.WORDY_TTS_TEST_URL||'http://127.0.0.1:8861'
const health=await(await fetch(endpoint+'/health')).json()
assert.equal(health.voice,'af_heart');assert.equal(health.provider,'go-sherpa')
await mkdir('test-results/tts',{recursive:true})
async function generate(text,speed,name){const response=await fetch(endpoint+'/synthesize',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({text,speed}),signal:AbortSignal.timeout(120000)});assert.equal(response.status,200);assert.equal(response.headers.get('content-type'),'audio/wav');const data=Buffer.from(await response.arrayBuffer());assert.equal(data.toString('ascii',0,4),'RIFF');assert.equal(data.toString('ascii',8,12),'WAVE');assert.equal(data.readUInt16LE(34),16);assert.equal(data.readUInt32LE(4)+8,data.length);const rate=data.readUInt32LE(24);const duration=(data.length-44)/(rate*2);assert(duration>0.1);let peak=0;for(let i=44;i<data.length;i+=2)peak=Math.max(peak,Math.abs(data.readInt16LE(i)));assert(peak>100,'silent recording');await writeFile(`test-results/tts/${name}.wav`,data);console.log(`${name}: ${duration.toFixed(2)}s, ${data.length} bytes, peak ${peak}`);return duration}
await generate('apple',1,'go-apple')
const normal=await generate('I eat an apple every day.',1,'go-sentence')
const slow=await generate('I eat an apple every day.',0.8,'go-slow')
assert(slow>normal)
await generate("I don't have 12 apples.",1,'go-contraction-number')
await generate('Zogwizzle',1,'go-unfamiliar-word')
const bad=await fetch(endpoint+'/synthesize',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({text:'apple',speed:0})});assert.equal(bad.status,400)
console.log('PASS: native Go speech, fixed voice, PCM audio, normal/slow, unfamiliar words and validation')
