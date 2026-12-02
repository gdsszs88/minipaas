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
| `fk1-banner-guard` | fk1（`fk1.smile520.top`）首页公告横幅是通过 ConfigMap `independent-caddy-config` 注入的；配置被回滚时按内容哈希补回，入口 JS 哈希失效时回退原版避免白屏 |
| `ycyfaka-view-guard` | 发卡站后台界面定制写在镜像层的 `/var/www/html`（不在 PVC），Pod 重建会还原；检测到 `menu-update` 版本角标就整包回灌 `/root/ycyfaka-overrides/override.tgz` |
| `fix-ycyfaka-view.py` | 生成上面那份定制：删后台公告区块与版本角标、品牌字样统一替换，改前自动备份到 `/data/backups/ycyfaka-view-<ts>` |

## fk1 首页横幅

`fk1-banner/banner.js` 是注入到首页的脚本（读取后台公告配置、在首页顶部渲染横幅、其他路径不渲染）；`fk1-banner/shell.html` 是 Caddy 直接返回的 SPA 骨架，横幅以 base64 内联进 `respond`，避免 heredoc 与 JS 缩进冲突。

重新生成时注意：Caddy 2.11 的 `respond` 里中文需 `decodeURIComponent(escape(atob(...)))` 才能正确解码。
