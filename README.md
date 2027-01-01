# matrix-brige

通过 NapCat 将 QQ 群聊和私聊接入 Matrix。这个仓库包含定制版 Pylon 和 OneBot WebSocket 中继。Synapse、NapCat 由外部提供，AstrBot 可选。

```text
QQ ↔ NapCat ↔ onebot-relay:23456 ↔ matrix-pylon:23457 ↔ Synapse ↔ Matrix 客户端
```

## 功能

- QQ 群头衔和名片按房间显示为 `【头衔】群名片`。空白或不可见的名片回退到昵称、已有名称或 QQ 号。每 30 分钟刷新群资料，每天比对用户头像内容。
- QQ 撤回转为 Matrix 原生撤回。反向通过 OneBot 的 `delete_msg` 处理，仍受 QQ 权限和时限限制。自己撤回私聊时只匹配当前账号下唯一的原会话。
- 支持图片说明、合并转发记录和 QQ 系统表情。客户端无法展示内嵌图片时可读文字说明。
- QQ 表情包的建议显示长边为 160 像素，保留原始文件和动画。只限制商城表情和带 QQ 表情标记的 GIF。普通静态图片即使被标为“动画表情”也不限制尺寸。实际显示尺寸由 Matrix 客户端决定。
- Python 中继处理心跳、重复消息、引用和发送者前缀。默认自己显示为 `fcxxz：你好`，其他人显示为 `【MX Alice】你好`。

## 使用已有 Synapse 和 NapCat

1. 复制 `.env.example` 为 `.env`，将 `MX_SELF_USER_ID` 改为自己的完整 Matrix ID，按需调整显示名。使用 AstrBot 时，将 `ASTRBOT_MX_TRIGGER_HOST` 填为提供对应 TCP 接口的服务名，端口为 23501。留空会关闭该功能。
2. 在项目根目录执行下列命令。首次运行会在 `data/` 生成配置模板。

   ```sh
   mkdir -p data state
   COMMIT=$(git rev-parse HEAD) docker compose build
   docker compose run --rm matrix-pylon
   ```

3. 编辑 `data/config.yaml`，填写 homeserver 地址和域名、应用服务地址、数据库、管理员权限。将 [配置片段](deploy/bridge.example.yml) 合并进对应配置段。应用服务在容器内监听所有接口，Synapse 通过 `http://matrix-pylon:23456` 访问。OneBot 单独使用 23457 端口。
4. 再运行一次 `docker compose run --rm matrix-pylon` 生成 `data/registration.yaml`。将它只读挂载给 Synapse，加入其 `app_service_config_files` 并重启 Synapse。将 Synapse 和 NapCat 接入 Compose 创建的 `matrix-brige` 网络，确保容器间能通过服务名互访。若用独立 PostgreSQL，也需确保 Pylon 能访问它。
5. 运行 `docker compose up -d`。在 Matrix 中私聊配置的桥机器人，使用 `login` 命令获取连接令牌。将 NapCat 的 OneBot 反向 WebSocket 配为 `ws://onebot-relay:23456`，使用该令牌，消息上报格式选数组。需要多人代发时，在相应房间按 Pylon 的 relay 配置启用代发。
6. 运行 `docker compose logs --tail 50 onebot-relay` 确认连接。检查消息、撤回和新头像时使用测试房间。

不要将上述 Compose 服务与使用相同注册信息的线上实例同时启动。运行时配置、注册文件、数据库和中继状态均留在本地。备份和迁移 Synapse 时同时保留媒体目录和数据库，以免头像地址存在但图片无法读取。

### 合并转发

QQ 聊天记录中的图片随发言内容在同一条 Matrix 消息里显示。客户端需支持富文本的内嵌图片。加密附件和视频保留为单独的媒体消息。每份记录最多读取 100 条、12 个媒体附件。

Sable 多选时会发送多个独立的转发事件。桥把同一房间、同一发送者连续送达且间隔不超过 900 毫秒的带转发标记的文字、图片和表情组合成一张 QQ 聊天记录卡片。普通发言和引用回复不参与。若原消息隐藏作者，卡片显示转发者。批次之间没有独立标识，快速连续操作可能合并，间隔过长则可能拆分。此功能需要同步更新 Go 桥及 Python 中继。

### 内置 QQ 表情

Go 桥内置 477 个系统表情，其中 331 个为动态表情。资源包约 52 MiB，Linux amd64 可执行文件约 71 MiB。内置表情包括「汪汪」和「好运加持」。安装后无需导入，也不用在运行时访问 QQ 资源站。表情首次使用时由桥上传到自己的 Matrix 媒体服务。客户端不支持内嵌图片时会显示文字。

如需替换图片或补充新编号，可选用 `data/qq-faces/s编号.png`。文件不存在时自动使用内置版本。已上传的编号优先复用 Matrix 缓存。资源说明见 [内置表情](pkg/msgconv/qqfaces/README.md)。

### AstrBot 引用识别（可选）

使用已有的 `qing_memory` 插件时，可在插件目录中对 `main.py` 应用 [代发消息归属补丁](deploy/astrbot/qing-memory-relay.patch)。先备份文件，使用 `git apply --check /path/to/qing-memory-relay.patch` 核对版本，确认通过后执行 `git apply /path/to/qing-memory-relay.patch` 并重启 AstrBot。已支持 `record_only` 和新前缀的部署无需重复应用。

中继向插件发送 `record_only: true` 时，插件仅保存代发消息的归属，避免将无说明的媒体或合并转发内容作为指令执行。引用代发消息时，插件去掉紧随引用的自动 @，保留用户额外添加的 @。旧消息的显示前缀仅用于识别引用，不授予身份权限。补丁中的 `fcxxz：` 应与自定义前缀一致。

### 开发和测试

桥接核心和表情处理使用 Go，源码编译版本见 [go.mod](go.mod)。OneBot 中继单独使用 Python 3.11。通过 Docker Compose 部署时，宿主机无需安装 Go 或 Python。以下命令用于本地开发，SQLite 测试还需要 C 编译器。

```sh
CGO_ENABLED=1 go test -tags nocrypto ./...
CGO_ENABLED=1 go vet -tags nocrypto ./...
python3 -m venv .venv
.venv/bin/python -m pip install -r relay/requirements.txt
.venv/bin/python -m unittest discover -s relay -v
docker compose config --quiet
```

### 来源与许可

Go 桥基于 [duo/matrix-pylon](https://github.com/duo/matrix-pylon/tree/077829f112379e1a28ed7924f91c5496481dc09a)，保留上游 Go 模块路径。2026-12-31 整理定制代码，加入撤回、表情、群成员资料、媒体说明、合并转发和中继。许可见 [AGPL-3.0](LICENSE)。
