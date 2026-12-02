# 发卡站运维手册（一发多站 · 镜像模式）

> 服务器：`root@192.129.217.73`　文档更新：2026-12-02
> 原则：**同一份镜像，每站一个独立应用**。改镜像只改镜像 tag，不动数据。

## 0. 现在有什么

| 站点 | 面板名称 | 工作负载 | 域名 | 数据卷（2Gi） | 数据库 |
|---|---|---|---|---|---|
| dujiao-next 发卡 | `djsfk` | `mp-djsfk-d02140` | fk1.smile520.top | `mp-djsfk-d02140-data` | SQLite（卷内） |
| 异次元发卡 | `ycyfk` | `mp-ycyfk-be7ccc` | fk.smile520.top | `mp-ycyfk-be7ccc-data` | MySQL `acg_faka`，表前缀 `acg_`（原站遗留，等于独占该库） |
| 构建器（无域名） | `djsbuild` | `mp-djsbuild-f8337b` | — | 无 | 只用于从 git 构建镜像，别删 |

默认镜像：`/etc/fk-sites/dj-image` = `localhost/minipaas/dj-faka:20261202`，`/etc/fk-sites/ycy-image` = `localhost/minipaas/ycy-faka:20261202`

> `--list` 的「镜像」列显示的是**下次升级会用到的镜像**（存在站点记录里的），不是容器此刻运行的 tag。同一个镜像常有好几个别名，看到 `mp-fk1-4f0ed9:1796202744` 这类旧名字属于正常，实际内容一样。

| 文件 | 作用 |
|---|---|
| `/usr/local/bin/djs-new-site` | dujiao-next 建站工具 |
| `/usr/local/bin/ycy-new-site` | 异次元发卡建站工具 |
| `/usr/local/lib/fksites/common.py` | 两个脚本共用的 API / k3s 封装 |
| `/etc/fk-sites/sites/<站名>.json` | 每站记录（应用 id、域名、卷、后台账号密码，600 权限） |
| `/etc/fk-sites/dj-redis.json` | redis 库号分配表 |
| `/etc/fk-sites/README.md` | 本手册副本 |

---

## 1. 建站（一条命令）

前置两件事，缺一不可：

1. 域名 A 记录指向 `192.129.217.73`（Caddy 才能签证书，DNS 没生效会 502）。
2. 面板有有效登录会话：浏览器打开 **https://panel.mini88.dpdns.org** 登录一次。脚本是借你浏览器的会话调 API 的，会话 **24 小时**过期，过期后脚本会报「面板没有有效会话了」，重登再跑即可。

> 面板进程只监听 `127.0.0.1:9080`，是你自己电脑的 localhost 时打不开——那个地址只在服务器本机有效。对外入口是 Caddy 反代的 `https://panel.mini88.dpdns.org`。域名不通时用 SSH 隧道：
>
> ```bash
> ssh -N -L 9080:127.0.0.1:9080 -o ProxyCommand="'/c/Program Files/Git/mingw64/bin/connect.exe' -H 127.0.0.1:10809 %h %p" -i ~/.ssh/id_ed25519_racknerd root@192.129.217.73
> # 保持窗口不关，浏览器开 http://127.0.0.1:9080
> ```

```bash
# dujiao-next 站
djs-new-site  <站名> <域名>          # 例：djs-new-site fk3 fk3.smile520.top

# 异次元发卡站
ycy-new-site  <站名> <域名>          # 例：ycy-new-site  yc2 fk2.smile520.top
```

脚本内部依次做 4 步，全程约 1-3 分钟：

```
建镜像模式应用（sourceType=image） → 绑域名 → 部署 → 建 2Gi 卷并挂到容器
```

**djs 站**完成后终端会打印后台地址和随机管理员账号：

```
完成：fk3  https://fk3.smile520.top
  后台: https://fk3.smile520.top/admin/  账号 admin  密码 Fkxxxxxxxx
  数据卷: mp-fk3-xxxxxx-data（2Gi），记录: /etc/fk-sites/sites/fk3.json
```

→ 立刻打开 `/admin/` 登录，第一件事改密码。**录商品之前先跑 `djs-new-site --list` 确认卷挂上了**（看「数据卷」列不是 `-`）。

**ycy 站**完成后直接打开域名走安装向导，MySQL 连接信息已由环境变量填好（不用手填），装完进后台改密码。数据落在容器的 `/app/data`（卷内）。

### 常用参数

| 参数 | 适用 | 说明 |
|---|---|---|
| `--pvc-size 3Gi` | 两者 | 数据卷大小，默认 2Gi |
| `--port 8080` | 两者 | 容器端口，默认 djs 8080 / ycy 80 |
| `--redis-host H --redis-port P` | djs | 用别的 redis，默认共用 `fk1-redis` |
| `--redis-db 8` | djs | 手动指定库号（缓存用 8、队列用 9） |
| `--admin-user X --admin-pass Y` | djs | 指定初始管理员，不写就随机 |
| `--prefix acg_xx_` | ycy | 指定表前缀，默认 `acg_<站名>_` |
| `--bundled` | ycy | 容器内自带 MariaDB+Redis，完全隔离，但每站多 300-400MB 内存 |
| `--no-deploy` | 两者 | 只建应用不部署，之后自己在面板点部署（点完记得 `--repair`） |

---

## 2. 日常命令速查

```bash
djs-new-site --list                       # 列 djs 站（站名/域名/状态/镜像/卷）
ycy-new-site --list                       # 列 ycy 站

djs-new-site --upgrade fk3 [新镜像]        # 换镜像升级，保留数据与域名
djs-new-site --repair  fk3                # 面板点过"部署"后，把数据卷挂回来
djs-new-site --import  fk3                # 把面板里手工建的站纳入管理
djs-new-site --image localhost/minipaas/dj-faka:20261210   # 改默认镜像
djs-new-site --rm fk3 [--purge]           # 删站（--purge 连数据卷一起删）
```

`ycy-new-site` 的用法完全一样。

> 脚本建的站就是面板里的正常应用：面板列表能看到、能改环境变量、能看日志和部署历史、能回滚镜像。**唯一改不了的是镜像地址本身**（面板配置里没有这个字段），换版本用 `--upgrade`。

---

## 3. 事故：不小心在面板点了「部署」，数据卷被冲掉

### 现象

站还能打开，但商品/订单/设置全空，像换了台新站；后台能登录，数据「丢了」。

### 原因

MiniPaaS 每次部署都会 `kubectl apply` 一份**不含 volumes 的 manifest**，把数据卷挂载抹掉。容器于是用镜像层的空数据库启动。**数据没有丢，一直在 PVC 里**。

### 修：一条命令

```bash
djs-new-site --repair fk3          # djs 站
ycy-new-site --repair yc2          # ycy 站
```

输出 `已重新挂载 mp-fk3-xxxxxx-data → mp-fk3-xxxxxx` 即完成，Pod 会自动滚动重启，刷新页面数据回来。

### 修：手写 kubectl（脚本不可用时）

先取部署名和数据卷名：

```bash
k3s kubectl -n minipaas-apps get deploy | grep -E "fk3|mp-"
k3s kubectl -n minipaas-apps get pvc | grep fk3
```

**djs 站**（挂 `/app/db`、`/app/uploads`、`/app/logs`，带 subPath）：

```bash
D=mp-fk3-xxxxxx                      # 换成实际部署名
V=mp-fk3-xxxxxx-data                 # 换成实际卷名
k3s kubectl -n minipaas-apps patch deploy $D --type=strategic -p '{
  "spec":{"template":{"spec":{
    "volumes":[{"name":"app-data","persistentVolumeClaim":{"claimName":"'$V'"}}],
    "containers":[{"name":"app","volumeMounts":[
      {"name":"app-data","mountPath":"/app/db","subPath":"db"},
      {"name":"app-data","mountPath":"/app/uploads","subPath":"uploads"},
      {"name":"app-data","mountPath":"/app/logs","subPath":"logs"}
    ]}]
  }}}}'
k3s kubectl -n minipaas-apps rollout status deploy/$D --timeout=240s
```

**ycy 站**（只挂 `/app/data`，无 subPath）：

```bash
D=mp-yc2-xxxxxx
V=mp-yc2-xxxxxx-data
k3s kubectl -n minipaas-apps patch deploy $D --type=strategic -p '{
  "spec":{"template":{"spec":{
    "volumes":[{"name":"app-data","persistentVolumeClaim":{"claimName":"'$V'"}}],
    "containers":[{"name":"app","volumeMounts":[
      {"name":"app-data","mountPath":"/app/data"}
    ]}]
  }}}}'
k3s kubectl -n minipaas-apps rollout status deploy/$D --timeout=240s
```

### 验证挂回来了

```bash
# 看卷和挂载点
k3s kubectl -n minipaas-apps get deploy $D -o jsonpath='{.spec.template.spec.volumes}{"\n"}{.spec.template.spec.containers[0].volumeMounts}{"\n"}'

# djs：能看到 dujiao.db 就对了
k3s kubectl -n minipaas-apps exec deploy/$D -- ls -l /app/db

# ycy：能看到 config/install/themes 就对了
k3s kubectl -n minipaas-apps exec deploy/$D -- ls /app/data
```

> 记住这条：**以后升级用 `--upgrade`，别在面板点「部署」**。真点了就 `--repair`，一行解决。

---

## 4. 删站（含删数据卷）

### 4.1 用脚本（推荐）

```bash
djs-new-site --rm fk3              # 删应用+域名+Secret，数据卷保留（可回滚）
djs-new-site --rm fk3 --purge      # 删应用，同时删数据卷（数据不可恢复）
```

会要求输入站名确认；加 `--yes` 跳过确认。`--purge` 还会回收 redis 库号和站点记录。

### 4.2 在面板删（脚本不删卷！）

面板删除要求输入应用名，会删掉 Deployment / Service / Secret / Caddy 路由和 state 记录，**但 PVC 是留下的**——面板里看不到站了，卷和 2Gi 数据还占着盘。

删完必须手动清卷：

```bash
# 1) 找卷名（按站名前缀找，mp-<站名>-<id后6位>-data）
k3s kubectl -n minipaas-apps get pvc | grep fk3

# 2) 删卷（local-path 回收策略是 Delete，删了 PVC 连磁盘目录一起回收）
k3s kubectl -n minipaas-apps delete pvc mp-fk3-xxxxxx-data

# 3) 确认没了
k3s kubectl -n minipaas-apps get pvc | grep fk3 || echo "卷已清理"
k3s kubectl -n minipaas-apps get deploy | grep fk3 || echo "工作负载已清理"
df -h / | tail -1
```

⚠️ 卷删了就是删了，只能靠备份恢复。删前建议先备份（见第 6 节）。

### 4.3 站点记录和残留

```bash
rm -f /etc/fk-sites/sites/fk3.json        # 站点记录（含后台密码）
cat /etc/fk-sites/dj-redis.json           # 看 redis 库号是否还占着，可手工删掉对应行
```

### 4.4 ycy 站：数据库里的表还在

ycy 默认共用 MySQL `acg_faka`，用 `ycy-new-site` 新建的站各用一套 `acg_<站名>_` 前缀的表。删站不会删表，确认不要了再清。

> ⚠️ 现有的 `ycyfk` 是原「异次元发卡」改名来的，它的 `ACG_DB_PREFIX` 是 `acg_`（历史遗留，没加站名），表名就是 `acg_commodity`、`acg_config` 这种。所以**删 ycyfk 时下面这段等于清空整个 `acg_faka` 库**，动手前务必先看清单再执行。新建站请用默认的 `acg_<站名>_`，不要手动写 `acg_`。

先确认某站的实际前缀：

```bash
k3s kubectl -n minipaas-apps get secret mp-<站名>-<id>-env -o go-template='{{range $k,$v := .data}}{{$k}}={{$v|base64decode}}{{"\n"}}{{end}}' | grep ACG_DB_PREFIX
```

```bash
# 取数据库密码（从站点的环境变量 Secret 里读，最可靠）
PW=$(k3s kubectl -n minipaas-apps get secret mp-yc2-xxxxxx-env -o jsonpath='{.data.ACG_DB_PASSWORD}' | base64 -d)

# 先看有哪些表
k3s kubectl -n minipaas-data exec db-mysql-6e8c33-0 -- \
  mysql -uminipaas -p"$PW" -N -e "SELECT table_name FROM information_schema.tables WHERE table_schema='acg_faka' AND table_name LIKE 'acg\_yc2\_%'"

# 确认无误后逐表删除（保留其它站）
for t in $(k3s kubectl -n minipaas-data exec db-mysql-6e8c33-0 -- \
    mysql -uminipaas -p"$PW" -N -e "SELECT table_name FROM information_schema.tables WHERE table_schema='acg_faka' AND table_name LIKE 'acg\_yc2\_%'"); do
  k3s kubectl -n minipaas-data exec db-mysql-6e8c33-0 -- \
    mysql -uminipaas -p"$PW" acg_faka -e "DROP TABLE IF EXISTS \`$t\`"
done
```

（`--bundled` 建的站不共用库，卷一删数据库跟着没了，不用做这步。）

---

## 5. 发新版（改了代码怎么上线）

服务器上有一个**专用构建器**应用 `djsbuild`（面板里能看到，不绑域名，**别删**）：它从 `gdspns/djs-faka` 的 main 分支构建镜像，产出的镜像给所有 djs 站共用。

### 流程

```bash
# 1) 改完代码推到 main（前端在 frontend/，后台在 internal/）
cd <仓库> && git push origin main

# 2) 等构建：djsbuild 每 2 分钟检查一次新提交，自动开构建；也可以手动触发
#    面板 → djsbuild → 部署；或：
#    curl -X POST -b "minipaas_session=<令牌>" http://127.0.0.1:9080/api/apps/app_f8337bbf889120bc/deploy
#    构建约 4-6 分钟（pnpm 装依赖 + 两个前端 vite build + go build）

# 3) 看构建结果和镜像 tag
k3s crictl images | grep djsbuild          # 最新那个时间戳就是刚构建的
# 或者看面板 djsbuild 的部署日志，末尾会打印 mp-djsbuild-f8337b:<时间戳>

# 4) 打稳定 tag（避免以后各站指向临时时间戳）
k3s ctr -n k8s.io images tag localhost/minipaas/mp-djsbuild-f8337b:<时间戳> \
    localhost/minipaas/dj-faka:20261210

# 5) 设为默认 + 逐站升级（保数据保域名，自动重挂数据卷）
djs-new-site --image localhost/minipaas/dj-faka:20261210
djs-new-site --upgrade djsfk
djs-new-site --upgrade djs1
```

### 建站与发版的关系

- 新建站默认用 `/etc/fk-sites/dj-image` 里的镜像，所以先 `--image` 设好再建站，新站直接是新版。
- 已建好的站不会自动跟随，要 `--upgrade`（或 `--upgrade <站名> <镜像>` 指定）。
- **不要**在面板给站点点「部署」升级，那会冲掉数据卷挂载（见第 3 节）。

### 构建失败怎么看

面板 → `djsbuild` → 部署日志。常见的两个：

| 现象 | 原因 / 解决 |
|---|---|
| `Rollup failed to resolve import "ohash"` | reka-ui 的间接依赖在 pnpm 严格隔离下解析不到，已在 `0fb9e31` 把 ohash 提为 admin/user 的直接依赖修掉 |
| `pnpm install` 超时 / 网络错误 | 构建机拉 npm 源不稳，重试一次通常就好 |
| Go 编译报 `undefined:` | 前端改的接口名与后端不一致，改代码后重推 |

## 6. 备份与恢复

### 备份（建议每周一次，删站/升级前必做）

```bash
TS=$(date +%Y%m%d-%H%M%S); mkdir -p /root/independent-backups

# djs 站（SQLite + 上传文件）
k3s kubectl -n minipaas-apps exec deploy/mp-djsfk-d02140 -- tar cf - -C /app db uploads \
  | gzip > /root/independent-backups/djsfk-$TS.tar.gz

# ycy 站（配置 + 上传的 logo/主题）
k3s kubectl -n minipaas-apps exec deploy/mp-ycyfk-be7ccc -- tar cf - -C /app data \
  | gzip > /root/independent-backups/ycyfk-$TS.tar.gz

ls -lh /root/independent-backups | tail -5
```

### 每日自动备份里有什么

服务器上 `independent-backup.timer` 每天 **03:32** 自动跑一次，产物在 `/root/independent-backups/<时间戳>/`（旧的按保留策略自动清）。除了业务数据，**建站工具链也在包里**：

| 包内路径 | 内容 |
|---|---|
| `system/djs-new-site`、`system/ycy-new-site` | 建站脚本本体 |
| `system/fksites-lib/common.py` | 两个脚本共用的 API / k3s 封装 |
| `system/fk-sites/` | 默认镜像、redis 库号表、本手册，以及 `sites/<站名>.json`（应用 id、数据卷名、后台账号密码，600 权限） |
| `system/RESTORE-BACKUP-JOB.txt` | 恢复步骤（含只恢复工具链的几行命令） |

换机器时 `restore.sh` 会自动把上面这些装回 `/usr/local/bin`、`/usr/local/lib/fksites`、`/etc/fk-sites`，不用手工抄脚本。

手动补做一次（比如刚改完脚本想立刻进包）：

```bash
systemctl start independent-backup 2>/dev/null || systemctl start independent-backup.service
systemctl is-active independent-backup.service     # inactive 即跑完
ls -l /root/independent-backups/$(ls -t /root/independent-backups | head -1)/system/ | grep -E "new-site|fk-sites"
```

> ⚠️ `sites/*.json` 里是各站后台账号密码的明文（文件 600，备份目录 700）。备份包等同机密文件，别随手丢到公开网盘。

### 恢复

```bash
# 1) 停掉站点，避免写入
k3s kubectl -n minipaas-apps scale deploy/mp-djsfk-d02140 --replicas=0

# 2) 用一个临时 Pod 把备份解到卷里
k3s kubectl -n minipaas-apps apply -f - <<'YAML'
apiVersion: v1
kind: Pod
metadata: {name: restore-tmp, namespace: minipaas-apps}
spec:
  restartPolicy: Never
  containers:
  - name: job
    image: localhost/minipaas/dj-faka:20261202
    command: ["/bin/sh","-c","sleep 3600"]
    volumeMounts: [{name: d, mountPath: /data}]
  volumes:
  - name: d
    persistentVolumeClaim: {claimName: mp-djsfk-d02140-data}
YAML

# 3) 传备份进 Pod 再解开（在服务器本地传给 Pod）
k3s kubectl -n minipaas-apps cp /root/independent-backups/djsfk-<TS>.tar.gz restore-tmp:/tmp/b.tar.gz
k3s kubectl -n minipaas-apps exec restore-tmp -- tar xzf /tmp/b.tar.gz -C /data

# 4) 删临时 Pod，启动站点
k3s kubectl -n minipaas-apps delete pod restore-tmp
k3s kubectl -n minipaas-apps scale deploy/mp-djsfk-d02140 --replicas=1
```

---

## 7. 常见报错

| 报错 | 原因 / 解决 |
|---|---|
| `面板没有有效会话了` | 浏览器登录一次 `https://panel.mini88.dpdns.org` 再跑（会话 24h 过期） |
| `面板里已经有叫 xxx 的应用了` | 站名重复，换一个，或先用 `--import xxx` 纳入管理 |
| `没有默认镜像，先执行 ...` | `/etc/fk-sites/dj-image` 丢了，用 `--image <镜像>` 重设 |
| `以下运行时密钥过弱、重复或仍为默认值` | 环境变量里的三个密钥重复或太短（手动建站常见），必须各站独立随机 |
| 站点 502 | DNS 没解析到本机，或证书还没签下来；`k3s kubectl -n minipaas-apps logs deploy/<名>` 看应用是否启动 |
| 站点能开但数据空 | 卷挂载被冲掉 → `--repair`（第 3 节） |
| `数据卷 xxx 不存在` | 卷被删了，只能从备份恢复；确认是否误删 |
| 磁盘满 | `df -h /`；`k3s crictl rmi --prune` 清旧镜像，`get pvc` 找无主卷 |

资源现状：磁盘 24G 可用（每站 2Gi，约 10 站），内存约 1G 可用（djs 站 ~40MB、ycy 站 ~110MB、bundled 站 ~400MB）。

---

## 8. 一页速查

```bash
# 建站
djs-new-site  fk3 fk3.smile520.top
ycy-new-site  yc2 fk2.smile520.top

# 看
djs-new-site --list
k3s kubectl -n minipaas-apps get pods,pvc | grep -E "fk3|fk4"

# 误点部署后救数据
djs-new-site --repair fk3

# 升级
djs-new-site --upgrade fk3

# 删站（先备份！）
djs-new-site --rm fk3 --purge
k3s kubectl -n minipaas-apps delete pvc mp-fk3-xxxxxx-data    # 面板删的站要手动删卷
```
