"""Check supported device and endpoint combinations. No daemon or credentials required."""
from itertools import product
import json
import os
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]


def resolve(files, extra, valid=True):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("KARASU_", "COMPOSE_"))}
    env.update(KARASU_UID="1000", KARASU_GID="1000", KARASU_MODELS_DIR="/tmp/models",
               KARASU_SPEECH_GPU_ID="3", KARASU_OCR_GPU_ID="5",
               KARASU_SPEECH_THREADS="4", KARASU_OCR_THREADS="2")
    command = ["docker", "compose", "--env-file", "/dev/null"]
    for name in files:
        command += ["-f", name]
    result = subprocess.run(command + ["config", "--format", "json"], cwd=ROOT, env=env | extra,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    if not valid:
        assert result.returncode, "Unexpected service selection"
        return
    if result.returncode:
        raise RuntimeError(result.stderr)
    return json.loads(result.stdout)["services"]


def validate(base, speech, ocr):
    env = {}
    files = [base]
    for task, device in [("speech", speech), ("ocr", ocr)]:
        key = "KARASU_" + task.upper() + "_"
        if device == "remote":
            env.update({key+"URL": "https://example.invalid/"+task, key+"MODEL": "private-"+task,
                        key+"API_KEY": "test-"+task, key+"DEVICE": "cuda"})
        else:
            env[key+"DEVICE"] = device
            if task == "speech" and device == "cuda":
                files.append("compose.models.yaml")
                env[key+"MODEL"] = "test"
    services = resolve(files, env)
    reader = services.pop("karasu")
    assert "deploy" not in reader and "gpus" not in reader
    for name, device, gpu, threads in [("speech", speech, "3", "4"), ("ocr", ocr, "5", "2")]:
        if device == "remote":
            assert name not in services
            assert reader["environment"]["KARASU_"+name.upper()+"_API_KEY"] == "test-"+name
            continue
        role = services[name]
        assert role["build"]["target"] == name and role["network_mode"] == "none" and role["read_only"]
        assert not role.get("ports") and all(m["target"] in ("/ipc", "/models") for m in role["volumes"])
        assert role["environment"]["KARASU_ML_DEVICE"] == device
        assert role["environment"]["KARASU_ML_THREADS"] == threads
        assert not any("KEY" in v or "URL" in v for v in role["environment"])
        if device == "cuda":
            devices = role["deploy"]["resources"]["reservations"]["devices"]
            assert len(devices) == 1 and devices[0]["device_ids"] == [gpu]
        else:
            assert not role.get("deploy")


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("Run with assertions enabled")
    for base in ("compose.yaml", "compose.desktop.yaml"):
        for pair in product(("cpu", "cuda", "remote"), repeat=2):
            validate(base, *pair)
    for option, target in [("cuda", "speech-cuda"), ("faster", "speech-faster-whisper")]:
        service = resolve(["compose.yaml", "compose.models.yaml", "compose."+option+".yaml"],
                          {"KARASU_SPEECH_MODEL": "test"})["speech"]
        assert service["build"]["args"]["SPEECH_BASE"] == target
        assert any(v["target"] == "/models" and v["read_only"] for v in service["volumes"])
    # compose.faster.yaml must require KARASU_SPEECH_MODEL and keep CPU device even if CUDA is set.
    resolve(["compose.yaml", "compose.models.yaml", "compose.faster.yaml"], {}, valid=False)
    faster_override = resolve(["compose.yaml", "compose.models.yaml", "compose.faster.yaml"],
                              {"KARASU_SPEECH_MODEL": "test", "KARASU_SPEECH_DEVICE": "cuda"})
    assert faster_override["speech"]["environment"]["KARASU_ML_DEVICE"] == "cpu"
    assert not faster_override["speech"].get("deploy")
    assert faster_override["karasu"]["environment"]["KARASU_SPEECH_DEVICE"] == "cpu"
    for base in ("compose.yaml", "compose.desktop.yaml"):
        folders = resolve([base, "compose.folders.yaml"],
                          {"KARASU_DATA": "/tmp/d", "KARASU_INBOX": "/tmp/i", "KARASU_PROCESSED": "/tmp/p"})
        assert folders["karasu"]["environment"]["KARASU_INBOX"] == "/inbox"
    https = resolve(["compose.yaml", "compose.https.yaml"],
                    {"KARASU_ORIGIN": "https://reader.example", "KARASU_PASSWORD_FILE": "/tmp/pw"})
    assert https["karasu"]["environment"]["KARASU_ORIGIN"] == "https://reader.example"
    legacy = resolve(["compose.yaml"], {"KARASU_DEVICE": "cuda", "KARASU_SPEECH_MODEL": "test"})
    assert legacy["speech"]["environment"]["KARASU_ML_DEVICE"] == "cuda"
    assert legacy["ocr"]["environment"]["KARASU_ML_DEVICE"] == "cpu"
    resolve(["compose.yaml"], {"KARASU_SPEECH_PROVIDER": "unknown"}, valid=False)
    resolve(["compose.yaml"], {"KARASU_OCR_DEVICE": "unknown"}, valid=False)
    print("PASS 18 CPU/CUDA/external combinations, compatibility selects, overrides, invalid targets")
