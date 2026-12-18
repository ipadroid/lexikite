import argparse
import io
import json
import ipaddress
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import soundfile as sf
import numpy as np
from kokoro_onnx import Kokoro

parser = argparse.ArgumentParser()
parser.add_argument("--models", default="data/models")
parser.add_argument("--port", default=8860, type=int)
arguments = parser.parse_args()
directory = Path(arguments.models)
engine = Kokoro(str(directory / "kokoro-v1.0.onnx"), str(directory / "voices-v1.0.bin"))


class ModelInputs:
    """Match inputs to ONNX metadata across Kokoro export versions.

    kokoro-onnx 0.4.9 supplies int32 speed for input_ids exports, while this
    pinned v1.0 export requires float32 speed and a batch dimension for style.
    """
    def __init__(self, session):
        self.session = session
        self.speed = 1.0

    def get_inputs(self):
        return self.session.get_inputs()

    def run(self, outputs, inputs):
        types = {'tensor(float)': np.float32, 'tensor(int64)': np.int64, 'tensor(int32)': np.int32}
        converted = {}
        for spec in self.get_inputs():
            source = [self.speed] if spec.name == 'speed' else inputs[spec.name]
            value = np.asarray(source, dtype=types[spec.type])
            if len(spec.shape) == 2 and value.ndim == 1:
                value = value[np.newaxis, :]
            converted[spec.name] = value
        return self.session.run(outputs, converted)


engine.sess = ModelInputs(engine.sess)
lock = threading.Lock()


class Handler(BaseHTTPRequestHandler):
    def internal_client(self):
        if not ipaddress.ip_address(self.client_address[0]).is_loopback or self.headers.get("Origin") or self.headers.get("Sec-Fetch-Site", "") not in ("", "none"):
            self.send_error(403, "internal clients only")
            return False
        return True

    def do_GET(self):
        if not self.internal_client():
            return
        if self.path != "/health":
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"ready":true,"voice":"af_heart","model":"kokoro-1.0"}')

    def do_POST(self):
        if not self.internal_client():
            return
        if self.path != "/synthesize":
            self.send_error(404)
            return
        try:
            length = int(self.headers.get("Content-Length", "0"))
            if length < 1 or length > 8192:
                raise ValueError("invalid request size")
            payload = json.loads(self.rfile.read(length))
            text = payload["text"].strip()
            speed = float(payload.get("speed", 1.0))
            if not text or len(text) > 300 or speed not in (1.0, 0.8):
                raise ValueError("invalid text or speed")
            with lock:
                engine.sess.speed = speed
                samples, sample_rate = engine.create(text, voice="af_heart", speed=speed, lang="en-us")
            output = io.BytesIO()
            sf.write(output, samples, sample_rate, format="WAV", subtype="PCM_16")
            data = output.getvalue()
            self.send_response(200)
            self.send_header("Content-Type", "audio/wav")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
        except (ValueError, KeyError) as error:
            self.send_error(400, str(error))
        except Exception as error:
            print(f"Synthesis error: {error}", flush=True)
            self.send_error(500, "synthesis failed")


print(f"Kokoro ready: af_heart at 127.0.0.1:{arguments.port}", flush=True)
ThreadingHTTPServer(("127.0.0.1", arguments.port), Handler).serve_forever()
