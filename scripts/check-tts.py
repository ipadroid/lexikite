"""Integration check against the running local speech worker; no internet needed."""
import io
import json
import urllib.request
import wave

def generate(text, speed):
    request = urllib.request.Request('http://127.0.0.1:8860/synthesize', data=json.dumps({'text': text, 'speed': speed}).encode(), headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(request, timeout=120) as response:
        assert response.headers['Content-Type'] == 'audio/wav'
        data = response.read()
    with wave.open(io.BytesIO(data)) as audio:
        assert audio.getsampwidth() == 2 and audio.getnchannels() == 1
        duration = audio.getnframes() / audio.getframerate()
        assert duration > 0.1
    print(f'{text} / {speed}: {len(data)} bytes, {duration:.2f}s')
    return duration

with urllib.request.urlopen('http://127.0.0.1:8860/health') as response:
    assert json.load(response)['voice'] == 'af_heart'
generate('apple', 1)
normal = generate('I eat an apple every day.', 1)
slow = generate('I eat an apple every day.', 0.8)
assert slow > normal, 'Slow speech must preserve the requested float speed'
print('PASS: consistent voice, integer normal speed, fractional slow speed and valid audio')
