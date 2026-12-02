"""fk 系列建站脚本的公共部分：MiniPaaS API + k3s 操作。"""
import base64
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime, timezone

API = "http://127.0.0.1:9080"
NS = "minipaas-apps"
CONF_DIR = "/etc/fk-sites"
SESSIONS = "/var/lib/minipaas/sessions.json"


def die(msg):
    print("错误: " + str(msg), file=sys.stderr)
    sys.exit(1)


def log(msg):
    print("· " + str(msg), flush=True)


def kc(args, check=True, timeout=600, stdin=None):
    proc = subprocess.run(
        ["k3s", "kubectl"] + args, capture_output=True, text=True, timeout=timeout, input=stdin
    )
    if check and proc.returncode != 0:
        die("kubectl %s 失败: %s" % (" ".join(args), (proc.stderr or proc.stdout)[:800]))
    return proc.stdout


def kube_name(value):
    out = re.sub(r"[^a-z0-9]+", "-", str(value).lower()).strip("-")
    return out or "app"


def id_suffix(app_id):
    return app_id.split("_", 1)[-1][:6]


def deployment_for(name, app_id):
    return "mp-%s-%s" % (kube_name(name), id_suffix(app_id))


def token():
    try:
        data = json.load(open(SESSIONS))
    except Exception as exc:
        die("读不到面板会话文件: %s" % exc)
    now = datetime.now(timezone.utc)
    live = []
    for key, item in data.items():
        try:
            exp = datetime.fromisoformat(item["expires"].replace("Z", "+00:00"))
        except Exception:
            continue
        if exp > now:
            live.append((exp, key))
    if not live:
        die("面板没有有效会话了。请先在浏览器登录一次 http://127.0.0.1:9080 ，然后重跑本命令")
    live.sort()
    return live[-1][1]


def api(method, path, body=None, timeout=1800):
    payload = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(
        API + path,
        data=payload,
        method=method,
        headers={"Cookie": "minipaas_session=" + token(), "Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read()
            return resp.status, (json.loads(raw) if raw else {})
    except urllib.error.HTTPError as exc:
        raw = exc.read()
        try:
            return exc.code, json.loads(raw)
        except Exception:
            return exc.code, {"raw": raw.decode("utf-8", "replace")[:600]}


def apps():
    status, data = api("GET", "/api/apps")
    if status != 200:
        die("读应用列表失败: %s" % data)
    return data


def find_app(name):
    return next((a for a in apps() if a.get("name") == name), None)


def server_id():
    status, data = api("GET", "/api/servers")
    if status != 200 or not data:
        die("读服务器列表失败: %s" % data)
    return data[0]["id"]


def create_app(name, domain, image, port, variables):
    body = {
        "name": name,
        "serverId": server_id(),
        "sourceType": "image",
        "buildType": "image",
        "image": image,
        "port": port,
        "variables": [{"key": k, "value": v} for k, v in variables.items()],
    }
    if domain:
        body["domains"] = [{"host": domain, "https": True, "targetPort": port}]
    status, data = api("POST", "/api/apps", body)
    if status not in (200, 201):
        die("建应用失败: %s" % json.dumps(data, ensure_ascii=False)[:800])
    return data


def deploy_app(app_id):
    status, data = api("POST", "/api/apps/%s/deploy" % app_id, {})
    if status != 200:
        die("部署失败: %s" % json.dumps(data, ensure_ascii=False)[:1500])
    return data


def delete_app(app_id, name, purge_pvc=False, pvc_name=None):
    status, data = api("DELETE", "/api/apps/" + app_id, {"confirmName": name})
    if status != 200:
        die("删除应用失败: %s" % json.dumps(data, ensure_ascii=False)[:800])
    if purge_pvc and pvc_name:
        kc(["-n", NS, "delete", "pvc", pvc_name, "--ignore-not-found"])


def secret_env(deploy):
    raw = kc(["-n", NS, "get", "secret", deploy + "-env", "-o", "json"], check=False)
    if not raw.strip():
        return {}
    data = json.loads(raw).get("data") or {}
    return {k: base64.b64decode(v).decode() for k, v in data.items()}


def deploy_claim_and_mounts(deploy):
    raw = kc(["-n", NS, "get", "deploy", deploy, "-o", "json"], check=False)
    if not raw.strip():
        return "", []
    spec = json.loads(raw)["spec"]["template"]["spec"]
    claim = ""
    for vol in spec.get("volumes") or []:
        pvc = vol.get("persistentVolumeClaim")
        if pvc:
            claim = pvc["claimName"]
            break
    mounts = []
    for container in spec.get("containers") or []:
        for mount in container.get("volumeMounts") or []:
            mounts.append({"mountPath": mount["mountPath"], "subPath": mount.get("subPath", "")})
    return claim, mounts


def ensure_pvc(name, size):
    if kc(["-n", NS, "get", "pvc", name], check=False).strip():
        log("卷 %s 已存在，直接使用" % name)
        return
    manifest = {
        "apiVersion": "v1",
        "kind": "PersistentVolumeClaim",
        "metadata": {"name": name, "namespace": NS},
        "spec": {
            "accessModes": ["ReadWriteOnce"],
            "storageClassName": "local-path",
            "resources": {"requests": {"storage": size}},
        },
    }
    kc(["apply", "-f", "-"], stdin=json.dumps(manifest))
    log("已建数据卷 %s（%s）" % (name, size))


def run_job(name, image, command, volumes, timeout=300):
    """跑一个一次性 pod：挂上给定卷，执行命令，等它结束。"""
    spec = {
        "apiVersion": "v1",
        "kind": "Pod",
        "metadata": {"name": name, "namespace": NS},
        "spec": {
            "restartPolicy": "Never",
            "containers": [{
                "name": "job",
                "image": image,
                "imagePullPolicy": "IfNotPresent",
                "command": ["/bin/sh", "-c", command],
                "volumeMounts": [{"name": v["name"], "mountPath": v["mountPath"]} for v in volumes],
            }],
            "volumes": [{"name": v["name"], "persistentVolumeClaim": {"claimName": v["claim"]}} for v in volumes],
        },
    }
    kc(["apply", "-f", "-"], stdin=json.dumps(spec))
    deadline = time.time() + timeout
    ok = False
    while time.time() < deadline:
        raw = kc(["-n", NS, "get", "pod", name, "-o", "json"], check=False)
        if raw.strip():
            try:
                phase = json.loads(raw)["status"].get("phase")
            except Exception:
                phase = None
            if phase == "Succeeded":
                ok = True
                break
            if phase == "Failed":
                break
        time.sleep(3)
    output = kc(["-n", NS, "logs", name], check=False)
    kc(["-n", NS, "delete", "pod", name, "--ignore-not-found"], check=False)
    if not ok:
        die("准备卷内容的临时任务失败:\n" + output[-800:])
    return output


def patch_mounts(deploy, claim, mounts):
    patch = {
        "spec": {
            "template": {
                "spec": {
                    "volumes": [{"name": "app-data", "persistentVolumeClaim": {"claimName": claim}}],
                    "containers": [{
                        "name": "app",
                        "volumeMounts": [
                            dict(
                                {"name": "app-data", "mountPath": m["mountPath"]},
                                **({"subPath": m["subPath"]} if m.get("subPath") else {})
                            )
                            for m in mounts
                        ],
                    }],
                }
            }
        }
    }
    kc(["-n", NS, "patch", "deploy", deploy, "--type=strategic", "-p", json.dumps(patch)])
    kc(["-n", NS, "rollout", "status", "deploy/" + deploy, "--timeout=240s"])


def record_path(name):
    return os.path.join(CONF_DIR, "sites", name + ".json")


def save_record(name, data):
    os.makedirs(os.path.join(CONF_DIR, "sites"), exist_ok=True)
    path = record_path(name)
    with open(path, "w") as fh:
        json.dump(data, fh, ensure_ascii=False, indent=1)
    os.chmod(path, 0o600)


def load_record(name):
    path = record_path(name)
    if not os.path.exists(path):
        return {}
    return json.load(open(path))


def drop_record(name):
    try:
        os.remove(record_path(name))
    except FileNotFoundError:
        pass


def read_conf(key, default=None):
    path = os.path.join(CONF_DIR, key)
    if os.path.exists(path):
        return open(path).read().strip()
    return default


def write_conf(key, value):
    os.makedirs(CONF_DIR, exist_ok=True)
    with open(os.path.join(CONF_DIR, key), "w") as fh:
        fh.write(value.strip() + "\n")
