# 一发多站（镜像模式）

一台服务器上开多个同样的发卡站：只构建一次镜像，之后每个站都是一个独立的
MiniPaaS 应用（独立 Deployment / Secret / 目录 / 域名），环境变量和数据各自隔离。

安装位置：

| 文件 | 作用 |
|---|---|
| `/usr/local/bin/fk-new-site` | dujiao-next（发卡）建站工具 |
| `/usr/local/bin/ycy-new-site` | 异次元发卡建站工具 |
| `/usr/local/lib/fksites/common.py` | 两个脚本共用的 API / k3s 封装 |
| `/etc/fk-sites/dj-image` | 新建 djs 站默认镜像 |
| `/etc/fk-sites/ycy-image` | 新建 ycy 站默认镜像 |
| `/etc/fk-sites/sites/<站名>.json` | 每站记录（应用 id、域名、卷、后台账号密码，600 权限） |
| `/etc/fk-sites/dj-redis.json` | redis 库号分配表 |

## 建站

```bash
fk-new-site  <站名> <域名>              # 例如 fk-new-site fk3 fk3.smile520.top
ycy-new-site <站名> <域名>              # 例如 ycy-new-site yc2 fk2.smile520.top
```

一条命令做完：建镜像模式应用 → 绑域名 → 部署 → 建 2Gi 数据卷并挂好。
djs 站会打印后台地址和随机管理员账号密码（`https://域名/admin/`）；
ycy 站建好后打开域名走安装向导，数据库信息已由环境变量填好。

常用参数：

| 参数 | 说明 |
|---|---|
| `--pvc-size 3Gi` | 数据卷大小，默认 2Gi |
| `--port 8080` | 容器端口，默认 djs 8080 / ycy 80 |
| `--redis-host H --redis-port P` | djs 站用别的 redis（默认共用 `fk1-redis`） |
| `--bundled` | 仅 ycy：容器内自带 MariaDB+Redis，完全隔离，但每站多 300-400MB 内存 |
| `--admin-user / --admin-pass` | 仅 djs：指定初始管理员账号 |

## 日常

```bash
fk-new-site --list                          # 列站
ycy-new-site --list
fk-new-site --upgrade fk3 <新镜像>           # 换镜像，保留数据与域名
fk-new-site --repair fk3                    # 面板点过“部署”后补挂数据卷
fk-new-site --rm fk3                        # 删站，保留数据卷
fk-new-site --rm fk3 --purge                # 删站并删卷（数据不可恢复）
fk-new-site --import fk3                    # 把面板里已有的站纳入管理
```

## 换镜像（发新版）

```bash
# 1) 让面板按 git 构建一次（新建一个临时 git 应用，或改现有 git 应用的提交）
# 2) 把新镜像打成稳定 tag
k3s ctr -n k8s.io images tag localhost/minipaas/mp-xxx-xxxxxx:<时间戳> \
    localhost/minipaas/dj-faka:20261210
# 3) 设为默认 + 逐个升级
fk-new-site --image localhost/minipaas/dj-faka:20261210
fk-new-site --upgrade fk3
```

## 六个坑

1. **在面板里点“部署”会冲掉数据卷挂载**（MiniPaaS 生成的 manifest 不含 volumes）。
   挂载没了容器就用容器层的空库启动，看着像数据丢了。此时跑 `--repair <站名>`
   即可挂回来，PVC 里的数据一直还在。所以日常升级请用 `--upgrade`，别在面板点部署。
2. **三个密钥必须各站独立**：`APP_SECRET_KEY / JWT_SECRET / USER_JWT_SECRET`
   每个站都是新建的随机值，共用了会导致 A 站登录态在 B 站有效。
3. **djs 站共用 `fk1-redis`**，库号自动分配（2/3、4/5…，缓存/队列各一个），
   最多 7 个站；分配表见 `/etc/fk-sites/dj-redis.json`。超了要给 redis 加库数或另起一台。
4. **ycy 默认共用 MySQL**（库 `acg_faka`），每站用独立表前缀 `acg_<站名>_`。
   备份/删站时表还在库里，需要按前缀单独处理。`--bundled` 可以完全隔离，但吃内存。
5. **资源**：每站 2Gi 卷（服务器约剩 24G，约 10 站），ycy 站空载约 110MB 内存、
   djs 站约 40MB，共享库模式下内存不是瓶颈。
6. **域名要能解析到这台机器**（A 记录），Caddy 会自动签证书；DNS 没生效时站点会 502。

## 备份

```bash
# djs 站：直接打包数据卷内容
k3s kubectl -n minipaas-apps exec deploy/mp-<站名>-<id> -- tar czf - -C /app db uploads | \
    gzip > /root/independent-backups/<站名>-$(date +%F).tar.gz
# ycy 站：/app/data（含 config、install、themes、上传的 logo 等）
k3s kubectl -n minipaas-apps exec deploy/mp-<站名>-<id> -- tar czf - -C /app data | \
    gzip > /root/independent-backups/<站名>-$(date +%F).tar.gz
```
