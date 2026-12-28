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
    for node in ("local", "world"):
        node_config = json.loads(docker("compose", "-f", str(base), "-f", "node.override.yml",
                                   "config", "--format", "json", env=dict(os.environ, CS_NODE=node)))
        cs = node_config["services"]["crowdsec"]
        assert "default" in cs["networks"]
        assert cs["networks"]["ui"]["aliases"] == ["lapi-" + node]
        assert node_config["networks"]["ui"]["name"] == "crowdsec"
        assert cs["ports"][0]["host_ip"] == "127.0.0.1"
        prefix = f"CONFIG_INSTANCES_{0 if node == 'local' else 1}_LAPI_AUTH_"
        assert ui["environment"][prefix + "USERNAME"] == "web-ui-" + node
        assert ui["environment"][prefix + "PASSWORD"] == f"PASSWORD_{node.upper()}"
    assert not ui.get("secrets")
    assert not ui.get("ports") and ui["environment"]["CONFIG_UI_READ_ONLY"] == "true"
    script, = ui["configs"]
    source = config["configs"][script["source"]]["file"]
    assert Path(source) == Path.cwd() / "bootstrap.mjs"
    data = root / "data"
    data.mkdir()
    password = "TestOnly123456"

    assert ui["environment"]["CONFIG_AUTH_OIDC_AUTO_LINK_USERNAME"] == "false"

    def run(mode, admin=password, secret="dummy-oidc-secret", reject=False,
            login=False, auto="true", link=None):
        settings = dict(ui["environment"], CROWDSEC_UI_AUTH_MODE=mode,
                        CROWDSEC_UI_OIDC_AUTO_LOGIN=auto,
                        CROWDSEC_UI_ADMIN_PASSWORD=admin, CROWDSEC_UI_OIDC_CLIENT_SECRET=secret)
        if link is not None:
            settings["CONFIG_AUTH_OIDC_AUTO_LINK_USERNAME"] = link
        if mode in ("local", "disabled"):
            del settings["CROWDSEC_UI_OIDC_CLIENT_SECRET"]
        args = [arg for key, value in settings.items() for arg in ("-e", f"{key}={value}")]
        cid = docker("run", "-d", "--network", "none", "-v", f"{data}:/app/data",
                     "-v", f"{source}:{script['target']}:ro", *args, ui["image"], *ui["command"])
        try:
            for _ in range(20):
                time.sleep(0.5)
                if docker("inspect", "-f", "{{.State.Running}}", cid) != "true":
                    assert reject and docker("inspect", "-f", "{{.State.ExitCode}}", cid) != "0"
                    break
                result = docker("exec", cid, "node", "-e", """
                    const api = 'http://127.0.0.1:3000/api/';
                    (async () => {
                      const status = await (await fetch(api+'auth/status')).json();
                      const health = await (await fetch(api+'health/lapi')).json();
                      const response = await fetch(api+'auth/login', {method:'POST',
                        headers:{'Content-Type':'application/json'},
                        body:JSON.stringify({username:'admin',password:'TestOnly123456'})});
                      const code = response.status;
                      const cookie = response.headers.get('set-cookie')?.split(';')[0];
                      const settings = cookie ? await (await fetch(api+'auth/settings',
                        {headers:{cookie}})).json() : {};
                      console.log(JSON.stringify({status, health, code, link:settings.oidcAutoLinkUsername}));
                    })().catch(()=>{});
                """)
                if not result:
                    continue
                assert not reject
                payload = json.loads(result)
                status = payload["status"]
                assert not status["setupRequired"]
                assert status["authEnabled"] == (mode != "disabled")
                assert status["passwordLoginDisabled"] == (mode == "oidc")
                assert status["oidcEnabled"] == (mode in ("oidc", "hybrid"))
                assert status["oidcAutoLogin"] == (mode == "oidc" and auto == "true")
                if login:
                    assert payload["code"] == 200
                    assert payload["link"] == (link == "true")
                if mode == "oidc":
                    assert payload["code"] == 403
                assert {i["id"] for i in payload["health"]["instances"]} == {"local", "world"}
                break
            else:
                raise RuntimeError("startup timed out")
            logs = docker("logs", cid, stderr=subprocess.STDOUT)
            assert password not in logs and "dummy-oidc-secret" not in logs
            print(mode, "rejected" if reject else "OK", flush=True)
        except Exception:
            print(docker("logs", "--tail", "12", cid, stderr=subprocess.STDOUT))
            raise
        finally:
            docker("rm", "-fv", cid)

    run("invalid", reject=True)
    run("oidc", secret="OIDC_SECRET", reject=True)
    run("local", admin="ADMIN_PASSWORD", reject=True)
    run("local", login=True)
    run("hybrid", admin="Different123", login=True, link="true")
    run("hybrid", login=True, link="false")
    run("oidc")
    run("disabled")
    run("local", admin="", login=True)
    assert (data / "config.yaml").is_file()
    data = root / "new"
    data.mkdir()
    run("oidc", auto="false")
    run("hybrid", login=True)
    run("local", login=True)
    data = root / "initial-disabled"
    data.mkdir()
    run("disabled")
    run("local", login=True)
