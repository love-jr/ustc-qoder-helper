# USTC Qoder Helper

为[中国科大词元工坊的 Qoder 共享额度](https://tokenworks.ustc.edu.cn/qoder/)提供多账号任务看板、额度检查和积分领取。项目使用 Python、FastAPI、Playwright Chromium 和 SQLite，前端静态文件随镜像部署，无需单独启动前端服务。

## OpenWrt 部署

GitHub Actions 分别在 x86_64 和 ARM64 上构建、运行测试并发布镜像。容器只包含运行时依赖和 Chromium Headless Shell。镜像名为 `ghcr.io/mskkjxjs/ustc-qoder-helper-openwrt`，Compose 固定发布版本。无需 Docker Hub 账号。首次使用请确认 OpenWrt 的 Docker 数据目录在空间充足的存储设备上，且能够访问学校网站。

在 OpenWrt 的持久化目录执行以下命令。也可以直接下载 [compose.yaml](https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest/download/compose.yaml) 并导入 Compose 面板。安装的是 `docker-compose` 独立命令时，请将下文的 `docker compose` 改为 `docker-compose`。

```sh
mkdir -p ustc-qoder-helper
cd ustc-qoder-helper
wget -O compose.yaml https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest/download/compose.yaml
docker compose up -d
docker compose ps
docker compose exec helper python -m helper.server fingerprint
docker compose exec helper cat /data/admin-token
```

通过 `https://公网IP或域名:52426` 访问。IPv6 地址用方括号包围，例如 `https://[2001:db8::10]:52426`。管理口令是最后一条命令输出的随机值，也可以提前设置 `ADMIN_PASSWORD`。它与科大统一认证密码相互独立。

Compose 在宿主机所有地址发布 TCP 52426。使用公网访问时，需要有可达的公网地址，配置 OpenWrt 防火墙允许访问对应端口，存在上级 NAT 时还需配置端口转发。容器不会修改路由器防火墙。运营商级 NAT 环境可使用已有的 IPv6 或穿透服务。

默认启用 HTTPS。首次启动会在数据卷生成自签名证书，浏览器默认不信任它。请通过可信管理通道核对上述 SHA-256 指纹后再登录。有固定域名或地址时，可以在首次启动前把 `TLS_HOSTS=router.example.org,192.0.2.10` 写入同目录的 `.env`，换成实际地址。更改地址列表会重新生成证书。已有反向代理和证书的用户可以设置 `TLS_MODE=off`，将明文 HTTP 限制在受保护的后端网络中，代理需保留原始 Host。需要使用自己的证书时设置 `TLS_MODE: custom`，只读挂载证书和私钥，在 Compose 的 environment 中分别指定 `TLS_CERT_FILE` 和 `TLS_KEY_FILE`，并确保容器用户 UID 1000 可读。

### 离线导入或 GHCR 无法拉取时

从 [GitHub Releases](https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest) 下载同一版本的 `compose.yaml`、`SHA256SUMS` 和一个镜像归档，复制到路由器的同一目录。运行 `uname -m` 判断架构。

| 架构 | 文件 |
| --- | --- |
| x86_64 | `ustc-qoder-helper-linux-amd64.tar.gz` |
| aarch64 / arm64 | `ustc-qoder-helper-linux-arm64.tar.gz` |

以 x86_64 为例，ARM64 设备将文件名中的 `amd64` 换成 `arm64`。

```sh
grep -E ' (compose.yaml|ustc-qoder-helper-linux-amd64.tar.gz)$' SHA256SUMS | sha256sum -c -
docker load -i ustc-qoder-helper-linux-amd64.tar.gz
docker compose up -d --no-build
```

如需自己构建，请在源码目录执行 `docker compose up -d --build`。源码中的 `compose.yaml` 用于构建，`compose.openwrt.yaml` 是直接部署的版本，发布时会重命名为 `compose.yaml`。

## 添加账号

1. 点击「添加账号」，输入本人的学工号或 GID、统一认证密码，可选填备注。首次输入可切换明文，提交或取消后清空输入框。保存后 WebUI 只显示保存状态，密码可以替换或移除，不能回显。建议先保留手动领取，核对站点数据后再开启自动领取。
2. 如需二次认证，点击「获取验证码」，在 WebUI 输入短信验证码并提交。验证码不入库。是否在学校统一认证中心信任该设备由本人选择。只有在自己管理的设备上才建议勾选。
3. 自动检查遇到短信验证会暂停该账号，不会自动发短信。登录管理面板后点击「短信验证」继续。验证页等待 10 分钟，重启服务或超时后请重新同步。
4. 每个账号有独立的浏览器上下文、加密会话和策略。勾选「加密保存密码」后，会话失效时可用密码重新登录。不保存密码时，会先尝试复用会话，需要密码时暂停等待输入。学校仍可能要求再次验证。
5. 在「账号设置」可以更改备注、更新或移除密码、暂停定时检查、开启自动领取，或从助手移除该账号。更新密码不会修改学校密码，已有的有效会话会继续使用。退出管理面板不会暂停后台检查。

## 判断和领取规则

- **使用率** 优先读取个人已用量与总量，用十进制交叉相乘比较，不用显示值判断。比如已用 849、总量 1,000，官网即使显示 85%，仍未达到 85% 的门槛。看板显示的百分比最多保留三位小数。
- **阈值** 默认跟随官网门槛，读不到时采用账号配置，初始值为 85%。关闭跟随后可提高本地阈值，网站自身的门槛和按钮限制始终生效。只有舍入后的数字且无法确认达标时暂停领取。
- **任务** 读取任务卡片、完成标记、已领取区域和原始领取按钮。完成状态与可领取状态分别判断。领取还取决于共享池、个人上限、当天名额及官网实时核验。
- **日常使用** 「立即同步」只读取状态。定时检查默认每 15 分钟执行一次，可设为 5 至 1,440 分钟。只有同时开启「定时检查」和「自动领取每日任务」，才会自动提交已完成的每日任务。首次添加、重新登录或验证后均先只读同步。
- **签到** 官网在领取时完成签到。可手动点「签到领取」，也可另行打开「同时允许签到领取」。助手不执行其他校园任务。
- **每月、悬赏及其他任务** 始终由用户手动确认。悬赏可能分次发放，卡片上的积分是任务标注金额，实际到账以官网返回为准。
- **重复保护** 同一账号的操作互斥，提交前先同步，提交后再读取额度。若请求超时且无法确定结果，会记录待核实状态，暂停该项重复提交，请在官网查看领取记录。防重记录按北京时间的自然日或自然月更新，实际兑换资格由网站决定。明确拒绝的任务会记录原因。
- **历史** 每个账号保留最近 100 条设置、异常及领取事件。读取失败时界面可能保留上一次快照，可根据同步时间识别旧数据。

## 配置与维护

可复制 `.env.example` 为 `.env`，修改后执行 `docker compose up -d`。以下配置均可留空。

| 配置 | 用途 |
| --- | --- |
| `PORT` | 宿主机 TCP 端口，默认 52426 |
| `TLS_MODE` | 默认 `auto`，也支持自备证书的 `custom` 和明文 HTTP 的 `off` |
| `TLS_HOSTS` | 用逗号分隔的域名或 IP，供自签名证书使用 |
| `ADMIN_PASSWORD` | 管理面板口令，至少 12 位。默认自动生成并保存在 `/data/admin-token` |
| `ENCRYPTION_KEY` | Fernet 密钥，默认自动生成到 `/data/master.key`。设置外部密钥后请独立备份 |
| `DATA_DIR` | 本地运行时的数据目录，默认 `./data`。镜像内固定使用 `/data` |
| `BROWSER_CHANNEL` | 本地调试时可指定已安装的浏览器通道，Windows 默认 `msedge`，Linux 默认 Playwright Chromium |

生产环境可用以下命令生成独立的 `ENCRYPTION_KEY`。请在首次部署前配置并妥善保存。已存在的数据库不能直接更换密钥。

```sh
python -c "from cryptography.fernet import Fernet; print(Fernet.generate_key().decode())"
```

Compose 使用命名卷 `helper-data`。升级时请在同一目录替换为新版 Compose 文件，并运行 `docker compose up -d`，停止请运行 `docker compose down`。删除数据卷会清除账号、会话和密钥。备份时停止服务，完整备份数据目录及外部密钥。默认密钥和数据库位于同一卷，掌握该卷读取权限的人可以解密账号数据。不要公开数据目录、管理口令或 `.env`。

一个管理口令可以管理所有账号。公开访问请使用 HTTPS。仅运行单副本和单个 Uvicorn worker，以免重复调度或丢失等待中的登录验证。

```sh
docker compose logs --tail 80 helper
docker compose ps
```

健康检查位于 `/healthz`，用于检查服务进程是否可用。它不代表学校网站可达。出现认证或任务解析异常时，先在官网检查账号、席位和额度。站点页面改变后，登录和提交适配位于 `helper/browser.py`，任务及额度解析位于 `helper/board.py`。

## 本地开发与测试

需要 Python 3.12 至 3.14 和 uv。在 Windows 安装了 Edge 的情况下可跳过 Chromium 安装步骤。Linux 本地首次运行需要 Playwright 的系统依赖。

```sh
uv sync --frozen
uv run playwright install --with-deps --only-shell chromium
uv run uvicorn helper.main:app --host 127.0.0.1 --port 52426 --no-access-log
```

本地管理口令保存在 `data/admin-token`。本地数据目录与 Docker 命名卷彼此独立。请避免为同一账号同时启用多个实例的自动领取。

```sh
uv run pytest -q
uv run ruff check helper tests
uv run ruff format --check helper tests
```

默认跳过需要浏览器的端到端测试。完整测试会在回环地址模拟认证和领取服务，不需要真实账号，不访问学校网站。

```sh
RUN_BROWSER_TESTS=1 uv run pytest -q
```

PowerShell 中可用以下命令运行完整测试。

```powershell
$env:RUN_BROWSER_TESTS = '1'
uv run pytest -q
```
