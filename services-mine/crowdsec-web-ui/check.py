"""Offline smoke test with disposable credentials and no Swarm deployment."""
import json
import os
import subprocess
import tempfile
import time
from pathlib import Path

os.chdir(Path(__file__).parent)


def docker(*args, **kwargs):
    return subprocess.check_output(["docker", *args], text=True, **kwargs).strip()


compose = ["compose", "--env-file", "../../compose.swarm.env",
           "-f", "../../docker-compose.yml", "-f", "../../compose.swarm.yml",
           "-f", "override.example.yml", "config"]
project = Path.cwd().parents[1]
env = dict(os.environ, CS_UI_READ_ONLY="", PWD=str(project))
config = json.loads(docker(*compose, "--format", "json", env=env))
ui = config["services"]["crowdsec-web-ui"]
assert set(ui["networks"]) == {"cs-ui-auth", "crowdsec"}
assert "cs-ui-auth" in config["services"]["https"]["networks"]
assert "crowdsec" not in config["services"]
mount, = ui["volumes"]
assert mount["type"] == "bind" and mount["target"] == "/app/data"
assert Path(mount["source"]) == project / "config-mine/crowdsec-web-ui/data"

with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    base = root / "base.yml"
    base.write_text('services: {crowdsec: {image: "crowdsecurity/crowdsec:v1.8.2", ports: ["127.0.0.1:8943:8080"]}}')
    for node in ("msk", "nl"):
        config = json.loads(docker("compose", "-f", str(base), "-f", "node.override.yml",
                                   "config", "--format", "json", env=dict(os.environ, CS_NODE=node)))
        cs = config["services"]["crowdsec"]
        assert "default" in cs["networks"]
        assert cs["networks"]["ui"]["aliases"] == ["lapi-" + node]
        assert config["networks"]["ui"]["name"] == "crowdsec"
        assert cs["ports"][0]["host_ip"] == "127.0.0.1"
        prefix = f"CONFIG_INSTANCES_{0 if node == 'msk' else 1}_LAPI_AUTH_"
        assert ui["environment"][prefix + "USERNAME"] == "web-ui-" + node
        assert ui["environment"][prefix + "PASSWORD"] == f"PASSWORD_{node.upper()}"
    assert not ui.get("secrets")
    assert not ui.get("ports") and ui["environment"]["CONFIG_UI_READ_ONLY"] == "true"
    args = []
    for key, value in ui["environment"].items():
        args.extend(["-e", f"{key}={value}"])
    data = root / "data"
    data.mkdir()
    cid = docker("run", "-d", "--network", "none", "-v", f"{data}:/app/data",
                 *args, ui["image"])
    try:
        for _ in range(25):
            time.sleep(1)
            if docker("inspect", "-f", "{{.State.Running}}", cid) != "true":
                break
            result = docker("exec", cid, "node", "-e",
                            "fetch('http://127.0.0.1:3000/api/health/lapi')"
                            ".then(r=>r.text()).then(console.log).catch(()=>{})")
            if "msk" in result and "nl" in result:
                assert (data / "config.yaml").is_file()
                print(result)
                break
        else:
            raise RuntimeError("LAPI health check timed out")
        if docker("inspect", "-f", "{{.State.Running}}", cid) != "true":
            raise RuntimeError(docker("logs", cid, stderr=subprocess.STDOUT)[-1200:])
    finally:
        docker("rm", "-fv", cid)
