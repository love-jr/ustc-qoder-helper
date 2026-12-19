# USTC Qoder Helper

为[中国科大词元工坊的 Qoder 共享额度](https://tokenworks.ustc.edu.cn/qoder/)提供多账号任务看板、额度检查和积分领取。项目使用 Python、FastAPI、HTTPX 和 SQLite，前端静态文件随镜像部署。

**从 v0.4.0 起，助手直接通过 HTTPS 访问学校网站。** 容器无需浏览器。已在真实站点验证统一认证密码登录、会话复用和任务读取。实测时学校没有触发短信验证，短信收发流程和积分提交只在模拟服务上验证过。是否需要二次认证由学校决定。

**看板只提供 HTTP，打开即可管理所有账号。** 能访问端口的人可以查看任务、领取积分、更改设置和移除账号。HTTP 会明文传输你输入的密码和验证码。请通过防火墙或反向代理限制访问。

## OpenWrt 部署

GitHub Actions 分别在 x86_64 和 ARM64 上构建、运行测试并发布镜像。镜像名为 `ghcr.io/mskkjxjs/ustc-qoder-helper-openwrt`，无需 Docker Hub 账号。运行镜像不含 Chromium、Playwright 或 Node.js。

[下载 compose.yaml](https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest/download/compose.yaml) 即可导入 DPanel。容器名为 `ustc-qoder-helper`，网络模式为 `bridge`，共享内存上限为 256 MB，宿主机将 TCP 52426 映射到容器的同一端口。默认使用 `:latest`，需要固定版本时可以改成 `:0.4.0`。

### 数据目录权限

Compose 将宿主机目录 `/mnt/softdata/Configs/ustc-qoder-helper` 挂载到 `/data`。首次启动时 Docker 会自动创建缺失的目录。镜像启动时先以 root 检查目录，需要时将属主和属组设为 `1000:1000`、权限设为 `700`，再切换到 UID/GID 1000 运行助手。使用 `docker run` 和 Compose 都会自动处理。

请使用本服务专用的可写目录。初始化只调整目录本身，保留其中的文件及其权限。宿主机文件系统需要支持修改 Linux 属主和权限。若自行指定非 root 用户，入口脚本会跳过初始化，挂载目录需事先可写。

**升级**　保留原挂载路径、数据库和加密密钥。如果 Compose 已使用 `:latest`，在 DPanel 中拉取新镜像并重新部署即可。助手会尝试复用旧版会话中的 Cookie。会话过期后，已保存密码的账号会尝试自动登录，未保存密码的账号需要手动输入。

### 启动服务

在 DPanel 中导入 Compose 并启动，或在 OpenWrt 上执行以下命令。安装的是 `docker-compose` 独立命令时，可用它替换 `docker compose`。

```sh
mkdir -p ustc-qoder-helper
cd ustc-qoder-helper
wget -O compose.yaml https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest/download/compose.yaml
docker compose pull
docker compose up -d
docker compose ps
```

在浏览器打开 `http://路由器地址:52426`，直接进入任务看板。IPv6 地址需要方括号，例如 `http://[2001:db8::10]:52426`。Compose 默认监听所有地址，应用不会修改路由器防火墙。

如需 HTTPS，可在反向代理终止 TLS，将根路径转发到上述 HTTP 地址，并保留外部请求的 Host（含非标准端口）。Nginx 可设置 `proxy_set_header Host $http_host;`。需要访问控制时，在反代或防火墙限制直连端口。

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
docker compose up -d --no-build --pull never
```

如需自己构建，请在源码目录执行 `docker compose -f compose.build.yaml up -d --build`。此方式使用命名卷 `helper-data`，与 OpenWrt 默认挂载目录相互独立。

## 添加账号

1. 点击「添加账号」，输入本人的学工号或 GID、统一认证密码，可选填备注。首次输入可切换明文，提交或取消后清空输入框。保存后 WebUI 只显示保存状态，密码可以替换或移除，不能回显。建议先保留手动领取，核对站点数据后再开启自动领取。
2. 如需二次认证，点击「获取验证码」，在 WebUI 输入短信验证码并提交。验证码不入库。是否在学校统一认证中心信任该设备由本人选择。只有在自己管理的设备上才建议勾选。
3. 自动检查遇到短信验证会暂停该账号，不会自动发短信。在看板点击「短信验证」继续。验证页等待 10 分钟，重启服务或超时后请重新同步。
4. 每个账号有独立的 HTTP 会话、加密存储和策略。勾选「加密保存密码」后，会话失效时可用密码重新登录。不保存密码时，会先尝试复用会话，需要密码时暂停等待输入。如遇其他验证方式或认证失败，助手会暂停该账号的定时检查，请在学校网站确认后手动同步。
5. 在「账号设置」可以更改备注、更新或移除密码、暂停定时检查、开启自动领取，或从助手移除该账号。更新密码不会修改学校密码，已有的有效会话会继续使用。关闭网页不会暂停后台检查。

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

OpenWrt 版在 `compose.yaml` 中直接设置端口、挂载路径和环境变量。若需指定外部加密密钥，请在首次启动前将 `ENCRYPTION_KEY` 加入服务的 `environment`。源码构建版可复制 `.env.example` 为 `.env`。

| 配置 | 用途 |
| --- | --- |
| `PORT` | 源码构建版的宿主机 TCP 端口，默认 52426。OpenWrt 版直接修改 `ports` 左侧的数字 |
| `ENCRYPTION_KEY` | Fernet 密钥，默认自动生成到 `/data/master.key`。设置外部密钥后请独立备份 |
| `DATA_DIR` | 本地运行时的数据目录，默认 `./data`。镜像内固定使用 `/data` |

生产环境可用以下命令生成独立的 `ENCRYPTION_KEY`。请在首次部署前配置并妥善保存。已存在的数据库不能直接更换密钥。

```sh
python -c "from cryptography.fernet import Fernet; print(Fernet.generate_key().decode())"
```

命令行升级时保留已有挂载，运行 `docker compose pull && docker compose up -d`，停止请运行 `docker compose down`。删除挂载目录会清除账号、会话和密钥。备份时停止服务，完整备份数据目录及外部密钥。默认密钥和数据库位于同一卷，掌握该卷读取权限的人可以解密账号数据。不要公开数据目录或 `.env`。

仅运行单副本和单个 Uvicorn worker，以免重复调度或丢失等待中的登录验证。

```sh
docker compose logs --tail 80 helper
docker compose ps
```

健康检查位于 `/healthz`，用于检查服务进程是否可用。它不代表学校网站可达。出现认证或任务解析异常时，先在官网检查账号、席位和额度。认证表单适配位于 `helper/cas.py`，会话和领取请求位于 `helper/portal.py`，任务及额度解析位于 `helper/board.py`。

## 本地开发与测试

需要 Python 3.12 至 3.14 和 uv。

```sh
uv sync --frozen
uv run uvicorn helper.main:app --host 127.0.0.1 --port 52426 --no-access-log
```

本地看板地址为 `http://127.0.0.1:52426`。本地数据目录与容器的挂载目录彼此独立。请避免为同一账号同时启用多个实例的自动领取。

```sh
uv run pytest -q
uv run ruff check helper tests
uv run ruff format --check helper tests
```

默认测试通过 HTTPX 模拟认证、短信验证和领取服务，不需要真实账号或浏览器。可选的 WebUI 测试使用 Playwright 操作本地看板，同样不会访问学校网站。Linux 可运行以下命令。

```sh
uv run --group ui playwright install --with-deps --only-shell chromium
RUN_BROWSER_TESTS=1 uv run --group ui pytest -q
```

Windows 默认使用已安装的 Edge。可通过 `BROWSER_CHANNEL` 指定其他浏览器通道。

```powershell
$env:RUN_BROWSER_TESTS = '1'
uv run --group ui pytest -q
```
