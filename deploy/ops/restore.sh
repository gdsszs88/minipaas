#!/usr/bin/env bash
#
# 从 independent-backups/<stamp> 恢复整套 MiniPaaS 环境到一台干净服务器。
#
# 用法（在新服务器的 root shell 里）：
#   ./restore.sh /root/independent-backups/2026-12-02_05-53-22
#
# 适用前提：
#   - 新机装了 k3s（版本与备份时一致，见 manifests 里的节点版本）
#   - 备份包已完整解压到 SRC 目录，且 SRC/SHA256SUMS 校验通过
#   - 新机 IP 与旧机不同时，需要之后单独改 DNS
#
# 脚本分 7 个阶段，每个阶段都可以单独重跑；失败会停在原地并打印当前位置。

set -uo pipefail

SRC="${1:-}"
if [ -z "$SRC" ] || [ ! -d "$SRC" ]; then
  echo "用法: $0 <备份包目录>   例: $0 /root/independent-backups/2026-12-02_05-53-22" >&2
  exit 2
fi
SRC="$(readlink -f "$SRC")"
STAGE_FILE=/root/.restore-stage
log()  { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }
warn() { printf '\033[1;33m[警告] %s\033[0m\n' "$*"; }
die()  { printf '\033[1;31m[失败] %s\033[0m\n' "$*" >&2; exit 1; }
mark() { echo "$1" > "$STAGE_FILE"; }

[ "$(id -u)" -eq 0 ] || die "请用 root 运行"

# ---------------------------------------------------------------- 0. 预检
log "0/7 预检"
[ -f "$SRC/SHA256SUMS" ] || die "缺少 SHA256SUMS，包不完整"
[ -f "$SRC/system/minipaas-control-plane.tar.gz" ] || die "缺少控制面备份"
[ -f "$SRC/manifests/cluster-resources.yaml" ] || die "缺少集群资源清单"
command -v k3s >/dev/null || die "未安装 k3s，请先: curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=<版本> sh -"
echo "包大小: $(du -sh "$SRC" | cut -f1)"
echo "本机 k3s: $(k3s --version | head -1)"

log "校验备份文件完整性（约 1-2 分钟）"
( cd "$SRC" && sha256sum -c --quiet SHA256SUMS ) || die "校验失败，备份包损坏，不要继续"
echo "校验通过"

# ---------------------------------------------------------------- 1. 文件层
log "1/7 还原文件系统（控制面 / 持久卷 / Caddy）"

systemctl stop minipaas 2>/dev/null
systemctl stop k3s 2>/dev/null
# k3s 停不干净时 containerd 还占着卷目录，等它退出
for i in $(seq 1 30); do pgrep -x k3s >/dev/null || break; sleep 1; done

# 1.1 控制面：state.json + master.key + builds + uploads + admin 密码
tar -xzf "$SRC/system/minipaas-control-plane.tar.gz" -C / || die "控制面解包失败"
[ -f /var/lib/minipaas/master.key ] || die "master.key 缺失，state.json 将无法解密"
echo "控制面已还原"

# 1.2 持久卷：SQLite(独角数卡) / uploads / 站点 config-pay-secrets
#     数据库目录也在其中，属冗余；真正的数据以 databases/*.sql 为准
if [ -f "$SRC/system/k3s-storage.tar.gz" ]; then
  mkdir -p /var/lib/rancher/k3s/storage
  tar -xzf "$SRC/system/k3s-storage.tar.gz" -C /var/lib/rancher/k3s/storage || die "持久卷解包失败"
  echo "持久卷已还原: $(du -sh /var/lib/rancher/k3s/storage | cut -f1)"
else
  warn "包里没有 k3s-storage.tar.gz（旧版本备份），SQLite 与 uploads 需要人工补齐"
fi

# 1.3 Caddy：证书私钥 + ip520/xz 等站点静态文件
if [ -f "$SRC/system/caddy-data.tar.gz" ]; then
  mkdir -p /var/lib/independent-caddy
  tar -xzf "$SRC/system/caddy-data.tar.gz" -C /var/lib/independent-caddy || die "Caddy 数据解包失败"
  echo "Caddy 数据已还原"
fi

# 1.4 运维脚本与 systemd 单元
[ -d "$SRC/system/independent-deploy.d" ] && cp -a "$SRC/system/independent-deploy.d" /etc/
for f in "$SRC"/system/*.service "$SRC"/system/*.timer; do
  [ -f "$f" ] && cp -a "$f" /etc/systemd/system/
done
for s in independent-backup backup-status deploy-all-sites independent-k3s-firewall; do
  [ -f "$SRC/system/$s" ] && install -m 755 "$SRC/system/$s" /usr/local/sbin/
done
[ -f "$SRC/system/minipaas-panel-injector.py" ] && install -m 755 "$SRC/system/minipaas-panel-injector.py" /usr/local/sbin/
[ -f "$SRC/system/ensure-ops-route.py" ] && cp -a "$SRC/system/ensure-ops-route.py" /root/minipaas-install/ 2>/dev/null
# 一发多站工具链：建站脚本 + 公共库 + 站点登记表（含每站应用 id、数据卷名、后台密码）
for s in djs-new-site ycy-new-site; do
  [ -f "$SRC/system/$s" ] && install -m 755 "$SRC/system/$s" /usr/local/bin/
done
if [ -f "$SRC/system/fksites-lib/common.py" ]; then
  install -d /usr/local/lib/fksites
  install -m 644 "$SRC/system/fksites-lib/common.py" /usr/local/lib/fksites/
fi
if [ -d "$SRC/system/fk-sites" ]; then
  cp -a "$SRC/system/fk-sites" /etc/
  chmod 700 /etc/fk-sites/sites 2>/dev/null || true
fi
systemctl daemon-reload
mark files

# ---------------------------------------------------------------- 2. 起 k3s + 导镜像
log "2/7 启动 k3s 并导入镜像"
systemctl start k3s
for i in $(seq 1 60); do
  kubectl get nodes --request-timeout=5s >/dev/null 2>&1 && break
  sleep 3
done
kubectl get nodes --request-timeout=10s | grep -q " Ready " || die "k3s 未就绪，检查 journalctl -u k3s"

if [ -f "$SRC/images/minipaas-managed-images.tar" ]; then
  echo "导入镜像（3GB 左右，约 3-5 分钟）"
  k3s ctr -n k8s.io images import "$SRC/images/minipaas-managed-images.tar" || die "镜像导入失败"
  echo "已导入: $(k3s ctr -n k8s.io images list -q | grep -c '^localhost/minipaas/') 个托管镜像"
else
  warn "包里没有镜像归档，全部应用将尝试从 registry-oci.zeabur.cloud 拉取"
fi
mark images

# ---------------------------------------------------------------- 3. 基础资源
log "3/7 建命名空间 / Secret / ConfigMap / PVC"
# 清单里混着 PV 与 Deployment，分层 apply：先 ns，再配置，再 pvc
TMP=$(mktemp -d)
python3 - "$SRC/manifests/cluster-resources.yaml" "$TMP" <<'PY'
import sys, re
src, out = sys.argv[1], sys.argv[2]
text = open(src).read()
# 按 "---" 切块，按 kind 归档
docs = re.split(r'\n---\s*\n', text)
buckets = {}
for d in docs:
    m = re.search(r'^kind:\s*(\w+)', d, re.M)
    if not m:
        continue
    k = m.group(1)
    buckets.setdefault(k, []).append(d)
# List 类型展开
expanded = {}
for k, items in buckets.items():
    if k == 'List':
        for d in items:
            for sub in re.split(r'\n(?=- apiVersion:)', d):
                mm = re.search(r'^\s*kind:\s*(\w+)', sub, re.M)
                if mm:
                    expanded.setdefault(mm.group(1), []).append(sub)
    else:
        expanded.setdefault(k, []).extend(items)
for k in ('Namespace','Secret','ConfigMap','PersistentVolumeClaim','Service','Deployment','StatefulSet','DaemonSet','Ingress'):
    if k in expanded:
        body = '\n---\n'.join(expanded[k])
        body = re.sub(r'^\s+(resourceVersion|uid|creationTimestamp|selfLink|generation|managedFields):.*\n', '', body, flags=re.M)
        open(f'{out}/{k}.yaml','w').write(body)
        print(f'{k}: {len(expanded[k])}')
PY

for k in Namespace Secret ConfigMap; do
  [ -f "$TMP/$k.yaml" ] && kubectl apply -f "$TMP/$k.yaml" >/dev/null 2>&1
done
# PVC 单独 apply：PV 由 local-path 重新生成，数据目录在第 4 步对齐
[ -f "$TMP/PersistentVolumeClaim.yaml" ] && kubectl apply -f "$TMP/PersistentVolumeClaim.yaml" 2>&1 | tail -3
mark base

# ---------------------------------------------------------------- 4. 工作负载 + 卷数据对齐
log "4/7 恢复工作负载并搬回持久卷数据"
# 还原包里的卷目录名形如 pvc-<旧uid>_<ns>_<claim>，新 PVC 会拿到新 uid 的目录。
# 这里按 <ns>_<claim> 后缀匹配，把旧数据搬进新目录。
declare -A OLDVOL
for d in /var/lib/rancher/k3s/storage/pvc-*; do
  [ -d "$d" ] || continue
  base=$(basename "$d")
  case "$base" in pvc-*_*_*) OLDVOL["${base#*_}"]="$d" ;; esac
done
echo "包内卷目录: ${#OLDVOL[@]} 个"

kubectl apply -f "$TMP/Service.yaml"      >/dev/null 2>&1 || true
kubectl apply -f "$TMP/Deployment.yaml"   >/dev/null 2>&1 || true
kubectl apply -f "$TMP/StatefulSet.yaml"  >/dev/null 2>&1 || true
kubectl apply -f "$TMP/DaemonSet.yaml"    >/dev/null 2>&1 || true
kubectl apply -f "$TMP/Ingress.yaml"      >/dev/null 2>&1 || true

# 等 PVC 全部 Bound（local-path 生成新目录）
for i in $(seq 1 40); do
  pending=$(kubectl get pvc -A --no-headers 2>/dev/null | grep -vc Bound || true)
  [ "${pending:-1}" -eq 0 ] && break
  sleep 3
done

# 逐个把旧数据搬进新目录（先停掉用到它的 Pod）
while IFS='|' read -r ns claim; do
  [ -n "$claim" ] || continue
  key="${ns}_${claim}"
  old="${OLDVOL[$key]:-}"
  [ -n "$old" ] || continue
  new=$(ls -d /var/lib/rancher/k3s/storage/pvc-*_${ns}_${claim} 2>/dev/null | head -1)
  [ -n "$new" ] || continue
  [ "$old" = "$new" ] && continue
  echo "对齐 $key: $(basename "$old") -> $(basename "$new")"
  kubectl scale deploy,statefulset -n "$ns" --all --replicas=0 >/dev/null 2>&1
  sleep 3
  if command -v rsync >/dev/null; then
    rsync -a --delete "$old"/ "$new"/
  else
    cp -a "$old"/. "$new"/
  fi
  kubectl scale deploy,statefulset -n "$ns" --all --replicas=1 >/dev/null 2>&1
done < <(kubectl get pvc -A --no-headers 2>/dev/null | awk '{print $1"|"$2}')
mark workloads

# ---------------------------------------------------------------- 5. 数据库
log "5/7 灌入数据库"
# PostgreSQL：pg_dumpall 里已含 CREATE ROLE / CREATE DATABASE，直接灌
for f in "$SRC"/databases/*-postgres.sql; do
  [ -f "$f" ] || continue
  name=$(basename "$f" -postgres.sql)
  ns=${name%%-*}
  pod=$(kubectl get pods -n "$ns" -l 'app' --no-headers 2>/dev/null | awk '/postgres/{print $1; exit}')
  [ -n "$pod" ] || pod=$(kubectl get pods -n "$ns" --no-headers 2>/dev/null | awk '/postgres/{print $1; exit}')
  [ -n "$pod" ] || { warn "找不到 $ns 的 postgres pod，跳过 $name"; continue; }
  echo "灌入 $name -> $ns/$pod"
  kubectl exec -i -n "$ns" "$pod" -- sh -lc 'exec psql -U "${POSTGRES_USER:-postgres}" -d postgres -v ON_ERROR_STOP=0' < "$f" >/dev/null 2>&1 \
    || warn "$name 灌入有报错，人工核对"
done

# MySQL：mysqldump 单库不含 CREATE DATABASE，先建库
for f in "$SRC"/databases/*-mysql.sql; do
  [ -f "$f" ] || continue
  name=$(basename "$f" -mysql.sql)
  ns=${name%%-*}
  pod=$(kubectl get pods -n "$ns" --no-headers 2>/dev/null | awk '/mysql/{print $1; exit}')
  [ -n "$pod" ] || { warn "找不到 $ns 的 mysql pod，跳过 $name"; continue; }
  db=$(grep -m1 -oE '^-- Current Database: `[^`]+`' "$f" | sed 's/.*`\(.*\)`/\1/')
  db=${db:-acg_faka}
  echo "灌入 $name -> $ns/$pod (库 $db)"
  kubectl exec -i -n "$ns" "$pod" -- sh -lc \
    "mysql -u\"\${MYSQL_USER:-root}\" -p\"\${MYSQL_PASSWORD:-\$MYSQL_ROOT_PASSWORD}\" -e 'CREATE DATABASE IF NOT EXISTS \`$db\`'" >/dev/null 2>&1
  kubectl exec -i -n "$ns" "$pod" -- sh -lc \
    "mysql -u\"\${MYSQL_USER:-root}\" -p\"\${MYSQL_PASSWORD:-\$MYSQL_ROOT_PASSWORD}\" '$db'" < "$f" >/dev/null 2>&1 \
    || warn "$name 灌入有报错，人工核对"
done

# Redis：把 rdb 放回去后重启
for f in "$SRC"/databases/*-redis.rdb; do
  [ -f "$f" ] || continue
  name=$(basename "$f" -redis.rdb)
  ns=${name%%-*}
  pod=$(kubectl get pods -n "$ns" --no-headers 2>/dev/null | awk '/redis/{print $1; exit}')
  [ -n "$pod" ] && kubectl cp "$f" "$ns/$pod:/data/dump.rdb" >/dev/null 2>&1 \
    && kubectl delete pod -n "$ns" "$pod" --wait=false >/dev/null 2>&1 \
    && echo "redis rdb 已放回 $ns/$pod"
done
mark databases

# ---------------------------------------------------------------- 6. 面板与定时器
log "6/7 启动 MiniPaaS 面板并恢复定时任务"
systemctl enable --now minipaas 2>/dev/null
systemctl enable --now independent-k3s-firewall 2>/dev/null
systemctl enable --now minipaas-panel-injector 2>/dev/null
systemctl enable --now independent-backup.timer 2>/dev/null
systemctl enable --now backup-status.timer 2>/dev/null
systemctl enable --now deploy-all-sites.timer 2>/dev/null
systemctl list-timers 'independent-backup.timer' 'backup-status.timer' --no-pager 2>/dev/null | head -3
mark timers

# ---------------------------------------------------------------- 7. 验收
log "7/7 验收"
kubectl get pods -A --no-headers 2>/dev/null | awk '{print $4}' | sort | uniq -c
echo
echo "不健康的 Pod："
kubectl get pods -A --no-headers 2>/dev/null | grep -vE "Running|Completed" || echo "  无"
echo
echo "站点数量: $(kubectl get ingress -A --no-headers 2>/dev/null | wc -l)"
echo "面板: http://127.0.0.1:9080/ （对外域名按 state.json 里的配置）"
echo
echo "剩余人工步骤："
echo "  1) 新机 IP 与旧机不同 → 改所有域名 DNS 的 A 记录"
echo "  2) 检查 ufw: ufw status，需放行 22/80/443/46312/2096"
echo "  3) 逐域名 curl 验证"
echo
echo "恢复完成。"
