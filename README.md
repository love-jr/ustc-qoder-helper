# USTC Qoder Helper

USTC Qoder Helper 帮你查看[中国科大词元工坊 Qoder](https://tokenworks.ustc.edu.cn/qoder/) 的额度和任务进度，手动或自动领取积分。可部署在 OpenWrt 或其他 Docker 主机上，通过 WebUI 为多个账号分别设置领取规则。

你可以让助手每天优先签到，自动领取已完成的每日任务，把每月和悬赏奖励留到需要时再领。除签到外，校园任务需要你自行完成。

[下载 Compose](https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest/download/compose.yaml) · [镜像仓库](https://github.com/users/mskkjxjs/packages/container/package/ustc-qoder-helper) · [版本与离线包](https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest) · [自动领取](#自动领取) · [首次额度](#首次额度) · [常见问题](#常见问题)

## 快速部署

镜像 `ghcr.io/mskkjxjs/ustc-qoder-helper:latest` 支持 Linux x86_64 和 ARM64。Go 后端直接访问学校网站，容器内无需浏览器或外部数据库。

| 配置 | 默认值 |
| --- | --- |
| WebUI | `http://主机地址:52426` |
| 容器名称 | `ustc-qoder-helper` |
| 主机数据目录 | `/mnt/softdata/Configs/ustc-qoder-helper` |
| 容器数据目录 | `/data` |

> [!IMPORTANT]
> WebUI 使用 HTTP，默认在所有主机地址开放端口，没有管理密码。能访问该端口的人可以操作所有账号。请用防火墙限制访问，或通过带访问控制的 HTTPS 反向代理提供外部访问。

### 使用 DPanel

在 DPanel 中新建 Compose 项目，导入 [compose.yaml](compose.yaml) 或粘贴下方配置。确认挂载路径指向专用目录，拉取镜像并部署。容器启动后即可[添加账号](#添加账号)。

<details>
<summary>展开完整 Compose 配置</summary>

```yaml
services:
  helper:
    image: ghcr.io/mskkjxjs/ustc-qoder-helper:latest
    container_name: ustc-qoder-helper
    restart: unless-stopped
    init: true
    ports:
      - "52426:52426"
    environment:
      TZ: Asia/Shanghai
      HOME: /tmp
    network_mode: "bridge"
    volumes:
      - /mnt/softdata/Configs/ustc-qoder-helper:/data
    shm_size: 256mb
```

</details>

### 使用命令行

在已安装 Docker 和 Docker Compose 的主机上，进入一个空目录执行以下命令。

```sh
wget -O compose.yaml https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest/download/compose.yaml
docker compose pull
docker compose up -d
docker compose ps
```

<details>
<summary>无法访问 GHCR 时，使用离线镜像部署</summary>

从[同一个 Release](https://github.com/mskkjxjs/ustc-qoder-helper/releases/latest) 下载 `compose.yaml`、`SHA256SUMS` 和对应架构的镜像包，放在同一目录。先校验文件，再导入镜像。

```sh
arch=amd64  # ARM64 / aarch64 设备请改为 arm64
archive="ustc-qoder-helper-linux-${arch}.tar.gz"
grep -F "  compose.yaml" SHA256SUMS | sha256sum -c - &&
  grep -F "  $archive" SHA256SUMS | sha256sum -c - &&
  docker load -i "$archive" &&
  docker compose up -d --no-build --pull never
```

</details>

## 添加账号

容器显示 `healthy` 后，在浏览器打开 `http://主机地址:52426`，将「主机地址」换成路由器或 Docker 主机的 IP。

1. 点击「添加账号」，输入学工号或 GID，填写统一身份认证密码。账号备注选填。
2. 默认勾选「加密保存密码，登录过期时自动续登」。助手会先复用登录会话，过期后再尝试用已保存的密码登录。未保存密码的账号需要手动重新登录。
3. 如果学校要求短信验证，点击「获取验证码」，输入收到的验证码并提交。可以勾选「在统一认证中心信任此设备」。后续是否需要验证由学校决定。
4. 在「账号设置」里选择领取方式，保存后点击「立即同步」执行一次检查。

只有首次输入密码时可以切换显示。保存后无法查看原密码，可在「账号设置」里选择「更新密码」或「不再保存密码」。

## 自动领取

**默认每 15 分钟检查一次，所有自动领取选项均关闭。** 检查间隔以分钟为单位，支持 1 至 1,440 的整数。

| 领取方式 | 「账号设置」中的选项 |
| --- | --- |
| 手动同步、手动领取 | 关闭「定时检查」 |
| 定时同步、手动领取 | 仅开启「定时检查」 |
| 自动领取每日任务，手动签到 | 开启「定时检查」和「自动领取每日任务」 |
| 自动领取每日任务，优先签到 | 开启「定时检查」、「自动领取每日任务」和「同时允许签到领取」 |
| 自动领取每月或悬赏奖励 | 开启「定时检查」和对应类别，无需开启每日任务 |

### 领取顺序

助手先处理官网要求的[首次额度](#首次额度)，再按以下顺序领取。未开启、已领取或暂不可领的任务会跳过。

**签到 → 其他每日任务 → 每月任务 → 悬赏任务**

领取签到奖励会同时完成当天的签到。悬赏可以分次发放，同一项每轮最多领取一次。无法识别类别的任务仅支持手动领取。

每领一笔，助手都会重新读取官网看板。使用率降到门槛以下时，本轮领取结束。

![任务看板示例，展示多账号切换、额度使用率、领取设置和各类任务的领取状态](docs/dashboard.png)

图中的示例账号已完成 2 项任务，加上可以直接领取的签到，共有 3 项可领。优先签到获得 500 积分后，使用率会从 `4,320 / 5,000 = 86.4%` 降到 `4,320 / 5,500 ≈ 78.5%`。按 85% 的门槛，本轮只会签到。

### 立即同步

- 开启「定时检查」时，点击「立即同步」会马上执行一轮已开启的领取规则。成功后不会推迟原定的下一次检查。如果定时检查已经到期，两次检查合并为一轮。
- 关闭「定时检查」时，「立即同步」只更新看板。仍可点击单项领取按钮。
- 添加账号、更新密码或完成短信验证时只读取状态。刷新浏览器只显示助手上次同步的结果。

## 首次额度

官网要求先领首次额度时，看板会在任务列表上方单独显示入口，首次额度不计入任务数。**解锁前，即使使用率已达任务阈值，也不能领取签到或其他任务奖励。**

- 开启「定时检查」和至少一类自动领取后，助手会**自动领取首次额度**。用满席位额度且官网开放入口后，等待下一次检查或点击「立即同步」即可。
- 想单独领取时，点击「领取首次额度」。本次仅提交这一笔，随后刷新额度。

以席位额度 3,000、首次发放 2,000、任务阈值 85% 为例。

| 已用 / 总额度 | 使用率 | 领取状态 |
| --- | --- | --- |
| 2,550 / 3,000 | 85% | 席位尚未用满，任务仍锁定 |
| 3,000 / 3,000 | 100% | 官网开放后可领取首次额度 |
| 3,000 / 5,000 | 60% | 已解锁，还需使用 1,250 积分 |
| 4,250 / 5,000 | 85% | 可领取符合条件的任务奖励 |

席位大小和首次发放金额以官网为准。官网未要求首次领取时，助手直接按普通任务规则判断。

## 常见问题

### 官网显示 85%，为什么还不能领？

助手直接读取词元工坊返回的页面，保留官网的皮肤选择和每日轮换。它通过额度字段、任务编号和领取表单识别数据。即使皮肤改变配色、图标、字段顺序或样式类名，只要这些信息仍可识别，就能继续工作。

助手优先用个人已用量和总额度计算。例如 `849 / 1,000 = 84.9%`，即使官网显示 85%，也还差 1 积分。若只读到舍入后的百分比且无法确认达标，助手会暂缓领取。

默认开启「跟随官网阈值」。读不到官网门槛时，使用自定值，初始为 85%。关闭该选项后，取自定值和官网门槛中的较高值。

若使用率已经达标，请查看看板是否提示领取首次额度，再检查对应任务的完成状态和官网领取按钮。

### 显示「待核实」或「等待验证」怎么办？

- **待核实**说明上次提交结果不明。先在[官网](https://tokenworks.ustc.edu.cn/qoder/)核对发放记录。助手会保留防重复提交记录，重启后仍生效。普通任务按周期解除限制，每月任务按北京时间自然月，其余按自然日。首次额度不随日期重置。
- **等待验证**时，该账号的定时检查暂停。点击「短信验证」继续。助手不会保存验证码，验证会话超过 10 分钟或服务重启后需重新同步。

「操作记录」保留每个账号最近 100 条记录。网络或官网异常时，助手会延长重试间隔，可在看板查看下次检查时间。

### 反向代理后能打开页面，为什么不能同步？

若操作时提示「请从同一站点操作」，检查代理是否保留了浏览器访问的主机名和端口。使用 Nginx 时可在对应的 `location` 中设置 `proxy_set_header Host $http_host;`。

### 容器一直重启怎么办？

先在 Compose 目录运行 `docker compose logs --tail 80 helper`。默认镜像启动时将 `/data` 目录本身的属主设为 `1000:1000`、权限设为 `0700`，再以该用户运行。若日志提示权限不足，请确认挂载目录支持修改属主和权限，且已有数据文件可由该用户读写。

若提示账号数据无法解密，请检查挂载路径和密钥是否与原部署一致，保留原文件。`/healthz` 仅检查服务是否响应，学校登录状态请查看账号看板。

## 更新与备份

使用 `latest` 时，在 DPanel 中拉取最新镜像并重新部署，或在原 Compose 目录执行以下命令。保留原有挂载路径。

```sh
docker compose pull
docker compose up -d
docker compose ps
```

备份时，先停止容器，复制整个数据目录，再启动容器。每个账号对应一个用 AES-256-GCM 加密的 `.account` 文件，默认密钥为 `/data/vault.key`。恢复时一并还原账号文件和密钥，每个数据目录只运行一个实例。

如需单独保管密钥，可在首次部署时给容器设置 `ENCRYPTION_KEY`，使用 32 字节随机数据的 URL 安全 Base64 编码并保留填充。请单独备份该密钥，已有数据时不要直接更换。

## 本地开发

使用 Go 1.26 或更高版本。WebUI 静态文件嵌入 Go 程序，无需单独构建前端。直接运行时数据写入 `./data`，可通过 `DATA_DIR` 指定其他目录。

```sh
go test ./...
go vet ./...
go run .
```

Go 测试使用模拟服务，无需真实账号。安装 Python、Playwright 和对应浏览器后，运行 `python tests/ui_smoke.py` 检查桌面和手机布局。测试在 Windows 上默认使用 Edge，在其他平台默认使用 Chromium。

也可执行 `docker compose -f compose.build.yaml up -d --build` 从源码构建并启动。该配置使用独立的 Docker 命名卷。如需自定义端口或密钥，可复制 [`.env.example`](.env.example) 为 `.env`，设置 `PORT` 或 `ENCRYPTION_KEY`。

密码登录、会话复用、看板读取和首次额度领取已在真实站点验证。实测时学校未触发短信验证，短信流程通过模拟服务测试。
