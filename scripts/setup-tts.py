"""Install local speech dependencies and verified model files (initial network required)."""
import hashlib
import pathlib
import subprocess
import sys
import urllib.request
import venv

root = pathlib.Path(__file__).resolve().parent.parent
environment = root / '.venv-tts'
if not environment.exists():
    venv.create(environment, with_pip=True)
python = environment / ('Scripts/python.exe' if sys.platform == 'win32' else 'bin/python')
subprocess.run([str(python), '-m', 'pip', 'install', '-r', str(root / 'scripts/requirements-tts.txt')], check=True)
models = root / 'data/models'
models.mkdir(parents=True, exist_ok=True)
files = {'kokoro-v1.0.onnx': 'beb0d1848dee9a49da392cc3df26958d46cfa35d321edf434f52949153f0df3a', 'voices-v1.0.bin': 'bca610b8308e8d99f32e6fe4197e7ec01679264efed0cac9140fe9c29f1fbf7d'}
for name, digest in files.items():
    target = models / name
    if target.exists() and hashlib.sha256(target.read_bytes()).hexdigest() == digest:
        continue
    temporary = target.with_suffix('.part')
    print('Downloading', name, flush=True)
    urllib.request.urlretrieve('https://github.com/thewh1teagle/kokoro-onnx/releases/download/model-files-v1.1/' + name, temporary)
    if hashlib.sha256(temporary.read_bytes()).hexdigest() != digest:
        temporary.unlink()
        raise RuntimeError('Model checksum mismatch: ' + name)
    temporary.replace(target)
print('Local speech engine installed. Restart go run ./cmd/api.')
