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
| `fk1-banner-guard`（**已停用**） | fk1 首页公告横幅曾用 Caddy 注入骨架的方案；公告已改为前端组件（`djs-faka` 的 `AnnouncementBanner.vue`）实现，2026-12-02 起定时器已 disable，脚本仅作历史留存 |
| `ycyfaka-view-guard` | 发卡站后台界面定制写在镜像层的 `/var/www/html`（不在 PVC），Pod 重建会还原；检测到 `menu-update` 版本角标就整包回灌 `/root/ycyfaka-overrides/override.tgz` |
| `fix-ycyfaka-view.py` | 生成上面那份定制：删后台公告区块与版本角标、品牌字样统一替换，改前自动备份到 `/data/backups/ycyfaka-view-<ts>` |

## fk1 首页公告（已改为前端实现）

公告卡现在由前台源码实现：`djs-faka/frontend/user/src/components/AnnouncementBanner.vue`，数据取 `public/config` 的 `announcement`，三套模板的首页都插在商品区上方，其他路由不渲染。后台改了公告内容即时生效，不再依赖 Caddy 配置与守护脚本。

下面的 Caddy 注入方案已停用（`fk1-banner-guard.timer` 已 disable，ConfigMap 已回退原版），仅保留踩坑记录：

- **导航栏是 `position:fixed; top:0; z-index:50`**，注入的横幅若按普通块元素插在 `body` 顶部会被整个盖住——这是最初"后台设了公告、首页顶部看不到"的根因。
- 注入页骨架写死了入口资源哈希（`/assets/index-XXXX.js|css`），前台一重新构建就失效。
- 前台对不存在的 `/assets/*` 会走 SPA 回退返回 **200 text/html**，健康检查不能只看状态码，要校验 `Content-Type`。
- 该方案还要和 MiniPaaS 每 10 分钟一次的 Caddy 配置 reconcile 抢写，本质是打补丁，因此改成了前端实现。
