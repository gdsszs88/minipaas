# 线上运维脚本（生产 VPS）

本目录是生产服务器上实际运行的运维脚本与 systemd 单元的快照，改动时请先改这里再同步到服务器，避免只存在于机器上。

所有脚本都不含明文口令：数据库 / Redis 凭据运行时从 Pod 环境变量（`MYSQL_PASSWORD`、`REDIS_PASSWORD` 等）读取。

## 备份与恢复

| 文件 | 服务器路径 | 说明 |
| --- | --- | --- |
| `independent-backup` | `/usr/local/sbin/independent-backup` | 全量备份，输出 `/root/independent-backups/<stamp>/` |
| `independent-backup.service/.timer` | `/etc/systemd/system/` | 每天定时执行 |
| `restore.sh` | `/root/minipaas-install/restore.sh` | 7 阶段恢复：文件层 → k3s 与镜像 → 分层 apply → PV 目录对齐 → 灌库 → 定时器与验收 |

备份包内容：`manifests/`（全部命名空间资源）、`databases/`（各 MySQL 库 + Redis dump）、`images/`（业务镜像）、`system/k3s-storage.tar.gz`（PVC 实际文件：`dujiao.db`、uploads、站点 config/pay/secrets/ssl/themes）、`system/caddy-data.tar.gz`（证书与静态站）、`bootstrap/`、`SHA256SUMS`。

## 守护脚本（幂等，靠 timer 反复兜底）

| 文件 | 解决的坑 |
| --- | --- |
| `firewall-guard` | 外部脚本重写 ufw/iptables 会丢掉 `-i lo` 与 `ESTABLISHED,RELATED`，导致 k3s 内部 6444 不通、站点回包被 DROP。每分钟补齐，并放行 46312 / 2096 面板端口 |
| `fk1-banner-guard` | fk1（`fk1.smile520.top`）首页公告横幅是 Caddy 在 `/` 返回一页注入过的骨架；MiniPaaS 会周期性重置 ConfigMap 把配置冲掉，这里按内容哈希补回；前台重新构建后入口资源哈希变化时自动改写骨架里的哈希，修不好就回退原版避免白屏 |
| `ycyfaka-view-guard` | 发卡站后台界面定制写在镜像层的 `/var/www/html`（不在 PVC），Pod 重建会还原；检测到 `menu-update` 版本角标就整包回灌 `/root/ycyfaka-overrides/override.tgz` |
| `fix-ycyfaka-view.py` | 生成上面那份定制：删后台公告区块与版本角标、品牌字样统一替换，改前自动备份到 `/data/backups/ycyfaka-view-<ts>` |

## fk1 首页横幅

`fk1-banner/banner.js` 是注入到首页的脚本（读取后台公告配置、只在首页顶部渲染横幅）；`fk1-banner/shell.html` 是 Caddy 对 `/` 直接返回的那一页（由线上 `index.html` 骨架 + 内联 base64 脚本组成，单行是正常的）。

几个必须知道的点：

- **导航栏是 `position:fixed; top:0; z-index:50`**。横幅必须 `fixed` 置顶且 `z-index` 更高，同时把导航栏整体下移、给 `body` 补等高 `padding-top`，否则横幅会被导航栏整个盖住（这就是第一版"设置了公告但首页顶部看不到"的原因）。
- 骨架里写死了入口资源哈希（`/assets/index-XXXX.js|css`），前台一重新构建就会失效；`fk1-banner-guard` 会从线上真实的 `/index.html` 取新哈希就地改写，改不动就回退原版。
- 前台对不存在的 `/assets/*` 会走 SPA 回退返回 **200 text/html**，所以健康检查不能只看状态码，必须校验 `Content-Type`。
- 重新生成：把 `banner.js` 做 base64，替换 `shell.html` 里 `atob('...')` 的内容，再把这整页 HTML 作为 `respond "..."` 的值写进 Caddyfile 的 fk1 块。Caddy 2.11 的 `respond` 里中文需 `decodeURIComponent(escape(atob(...)))` 才能正确解码；页面里不能出现双引号（属性不加引号、脚本走 base64）。

改完在服务器上的应用顺序：`caddy validate` 校验 → 更新 ConfigMap `independent-caddy-config` → `caddy reload` → curl 首页看字节数（横幅版约 10KB，原版约 0.5KB）。
