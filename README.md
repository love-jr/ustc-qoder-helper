# USTC Qoder Helper

在 OpenWrt 或其他 Docker 主机上查看[中国科大词元工坊 Qoder 看板](https://tokenworks.ustc.edu.cn/qoder/)并领取积分。助手不会代做校园任务。每个账号独立保存登录状态、额度阈值、任务设置和领取记录。

Go 后端直接通过 HTTPS 访问统一身份认证中心和词元工坊。从看板 HTML 读取任务卡片和额度，使用站点的 `POST /qoder/api/claim` 接口提交领取。运行镜像只包含一个静态程序和根证书，WebUI 已嵌入程序。

## OpenWrt 快速部署

[下载 Compose](https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest/download/compose.yaml) 导入 DPanel，拉取镜像并部署。`ghcr.io/mskkjxjs/ustc-qoder-helper:latest` 支持 x86_64 和 ARM64，无需 Docker Hub 账号。若原先使用了同名镜像，务必先拉取。

命令行部署可执行以下命令。

```sh
mkdir -p ustc-qoder-helper
cd ustc-qoder-helper
wget -O compose.yaml https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest/download/compose.yaml
docker compose pull
docker compose up -d
docker compose ps
```

打开 `http://路由器地址:52426`，添加账号。默认使用 bridge 网络，在全部主机地址监听 TCP 52426。WebUI 采用 HTTP，无管理密码，能连接端口的客户端可以管理所有账号。请按需通过防火墙限制访问或自行反向代理 HTTPS。反代请保留外部 Host 和端口，Nginx 可配置 `proxy_set_header Host $http_host;`。

Go 版按新安装使用，不导入旧版数据库。数据目录为 `/mnt/softdata/Configs/ustc-qoder-helper:/data`。镜像以 root 启动时仅检查和设置 `/data` 目录自身的属主和权限，然后以 UID/GID 1000 运行。若指定了容器用户，请确保数据目录对该用户可写。每个数据目录只运行一个实例。

## 登录和会话

1. 添加学工号或 GID、密码和可选备注。首次输入密码时可切换显示，保存后只能替换或删除。勾选「加密保存密码」后，会话过期时会自动尝试密码登录。
2. 每次同步优先复用会话。学校若要求短信验证，定时检查会暂停。点击「获取验证码」才会发起短信请求。输入验证码后可选择是否信任设备，验证码不会保存。等待超过 10 分钟或服务重启后需重新同步。
3. 未保存密码且会话失效，或遇到无法处理的额外认证时，助手暂停该账号并等待手动操作。是否触发二次认证由学校决定。
4. 已在真实站点测试密码登录、会话复用和看板读取。测试时学校未触发短信验证。短信流程与积分提交通过模拟服务验证。

## 自动领取

可在添加账号时或「账号设置」中按账号配置。定时检查间隔可设为 1 至 1,440 分钟的整数，默认 15 分钟。关闭「定时检查」会暂停所有自动领取，仍可手动领取。

开启「定时检查」后，点击「立即同步」会马上按已开启的规则检查并领取一次，无需等到下个检查时间。成功同步会保留尚未到期的定时检查。若检查时间已到，本次同步会完成这一轮，避免重复提交。关闭「定时检查」时，「立即同步」只刷新任务和额度。

首次添加账号、更新登录凭据和完成短信验证后只读取状态。刷新网页只查看助手保存的最新记录。

| 类别 | 默认 | 规则 |
| --- | --- | --- |
| 签到 | 关闭 | 须同时开启每日任务。可领时优先签到，领取动作会完成签到 |
| 其他每日任务 | 关闭 | 签到未开启、不可领或已领时，继续检查其余每日任务 |
| 每月任务 | 关闭 | 可单独开启，排在每日任务之后 |
| 悬赏任务 | 关闭 | 可单独开启，最后处理。每轮同一项最多提交一次，官网仍允许分次领取时等待下一轮 |
| 未识别的类别 | 手动 | 不自动提交 |

- 每次领取前核对完成标记、周期、个人额度、官网按钮和表单。每次提交后重新读取看板。若使用率回落到门槛以下，立即停止本轮领取。
- 默认跟随官网的使用率门槛，读取不到时使用账号设置，初始为 85%。关闭跟随后也会遵守官网下限。通过已用量和总量精确计算，`849 / 1,000` 即使显示成 85% 仍不可领。若只有舍入值且不能确定是否达标，暂停领取。
- 同一账号的操作互斥。提交前先保存防重记录，超时后尝试核实。当结果仍不明确时，本周期内暂停重新提交，请在官网查看记录。每月任务按北京时间自然月更新，其他按自然日。实际发放以官网为准。
- 每个账号保留最近 100 条事件。读取失败时可以查看上次快照和同步时间。

## 数据与维护

安装时自动创建 `/data/vault.key`，每个账号各有一个加密的 `.account` 文件，使用 AES-256-GCM。若需单独保管密钥，可在首次部署时设置环境变量 `ENCRYPTION_KEY`，内容为 32 字节随机数的 URL-safe Base64 编码（含填充）。运行后勿直接更换密钥。备份时先停止服务，保留整个数据目录和任何外部密钥。拥有密钥和数据文件的人可解密账号。

健康检查 `/healthz` 用于判断进程能否响应。若遇网络、认证或额度问题，可先检查学校网站和账号事件。

```sh
docker compose logs --tail 80 helper
docker compose pull
docker compose up -d
```

### 离线导入

从同一个 [Release](https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest) 下载 `compose.yaml`、`SHA256SUMS` 和对应架构的镜像包。x86_64 选择 `amd64`，aarch64 选择 `arm64`。

```sh
arch=amd64
archive="ustc-qoder-helper-linux-${arch}.tar.gz"
grep -E " (compose.yaml|$archive)$" SHA256SUMS | sha256sum -c -
docker load -i "$archive"
docker compose up -d --no-build --pull never
```

## 开发与测试

需要 Go 1.26 或更高版本。开发运行默认在当前目录的 `data` 下存储数据，可用 `DATA_DIR` 指定独立目录。

```sh
go test -race ./...
go vet ./...
go run .
```

测试用模拟认证与积分服务，无需真实账号。可选的 `tests/ui_smoke.py` 通过 Python 和 Playwright 离线测试手机和桌面界面，Windows 默认使用 Edge。此脚本及测试工具不会进入镜像。

本地构建可以运行 `docker compose -f compose.build.yaml up -d --build`，使用独立的命名卷。GitHub Actions 在两个原生架构上分别测试并构建镜像，发布版本同时提供离线归档与校验值。
