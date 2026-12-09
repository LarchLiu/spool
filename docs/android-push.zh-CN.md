# Android 跨服务器推送

Android APK 不内置 Firebase 项目。同一个 APK 可以连接使用不同 Firebase 项目的
Relay，并同时订阅多台 Spool 服务器。开启通知后，App 通过当前已登录的 Spool 服务器
取得其 Relay 提供的 Firebase 客户端配置，并按配置获取对应的 FCM 注册 token。
Firebase 发送凭据只存放在 Relay，不会发送给 Spool 服务器或 Android。

通知频道为：任务结果（成功、失败）、待审批、聊天消息（私聊、群聊）。
列表状态图标不依赖通知权限。Desktop 的原生通知和 Web/PWA 的 Web Push 保留各自
现有通道；它们与 Android 使用相同的会话事件 ID。

## Relay 配置

1. 为每个需要推送的 Relay 选择一个 Firebase 项目，启用 Firebase Cloud Messaging HTTP v1 API。
2. 在该项目登记正式包名 `com.cloudgeek.spool.android`，下载包含该包名的客户端
   `google-services.json`。如需支持开发包，也登记 `com.cloudgeek.spool.android.dev`，并确认
   同一份 JSON 含有对应的客户端条目。
3. 为同一项目创建具有 FCM 消息发送权限的服务账号，下载 JSON 密钥。Relay 会自动获取和
   续期 OAuth 短期令牌。
4. 按下面的部署方式给 Relay 配置两个文件。`SPOOL_RELAY_FCM_CLIENT_CONFIG` 指向客户端
   `google-services.json`；`SPOOL_RELAY_FCM_CREDENTIALS` 指向服务账号密钥。

构建和发布 APK 不需要上述文件，也无须配置 GitHub Actions 变量。未配置推送的 Relay 仍可
用于普通连接和 Web 发布；如果配置未包含匹配包名，只有该包无法通过此 Relay 登记通知。
如果提供了客户端文件，Relay 启动时会校验其格式及发送凭据是否属于同一项目。

### systemd

仓库提供的 unit 使用 `DynamicUser=yes`。将密钥安装为仅 root 可读，并通过 systemd
凭据交给服务；不需要给动态用户开放 `/etc/spool-relay` 的访问权限：

```sh
sudo install -o root -g root -m 0600 firebase-service-account.json /etc/spool-relay/firebase-service-account.json
sudo install -o root -g root -m 0600 google-services.json /etc/spool-relay/google-services.json
sudo systemctl edit spool-relay
```

在 drop-in 中加入：

```ini
[Service]
LoadCredential=firebase-service-account.json:/etc/spool-relay/firebase-service-account.json
LoadCredential=google-services.json:/etc/spool-relay/google-services.json
Environment=SPOOL_RELAY_FCM_CREDENTIALS=%d/firebase-service-account.json
Environment=SPOOL_RELAY_FCM_CLIENT_CONFIG=%d/google-services.json
```

不要在 `/etc/spool-relay/relay.env` 中定义这两个变量，即使是空值也会覆盖 drop-in。
然后运行 `sudo systemctl restart spool-relay`。

### Docker Compose 与直接运行

直接运行时，将两个变量设为 Relay 进程能够读取的绝对路径。Docker Compose 中路径必须
指向容器内的文件，可增加一个本地覆盖文件。服务容器以 UID `10001` 运行；确保它能
读取挂载文件，不要为了容器访问而将服务账号密钥设为全局可读：

```yaml
services:
  relay:
    environment:
      SPOOL_RELAY_FCM_CREDENTIALS: /run/secrets/firebase-service-account.json
      SPOOL_RELAY_FCM_CLIENT_CONFIG: /run/secrets/google-services.json
    volumes:
      - ./firebase-service-account.json:/run/secrets/firebase-service-account.json:ro
      - ./google-services.json:/run/secrets/google-services.json:ro
```

不要将这份密钥提交到仓库或通过管理 API 返回。Relay 需要出站访问 Google OAuth
和 FCM HTTPS 服务。手机需要可用的 Google Play 服务和 FCM 网络连接。

使用运行时配置需要更新 Relay、Android App 和提供工作区的 Spool Server 或 Desktop。
更换 Relay 或 Firebase 项目不需要重编 APK；更新 Relay 配置后重启，Android 会在下次同步订阅时获取新配置
并重新登记。只配置发送凭据的旧部署仍可服务旧客户端，但新 APK 无法发现配置，须补充
`google-services.json`。

## Relay 通过 Spool 服务器出站

Relay 无法访问 Google、但某台 Spool 服务器可以访问时，可将该服务器设为
FCM 出站节点。Firebase 服务账号、私钥和 OAuth 访问令牌仍保留在 Relay；
Spool 只转发 TLS 字节，不需要 Firebase SDK 或账号配置，也不处理通知内容。

1. 在选中服务器的 **Desktop → 服务 → Spool Relay** 中打开
   **允许 Relay 使用此服务器出站**。默认关闭，保存后立即生效；关闭时会立即
   取消已有出站连接，不需要重启 Spool 或停止任务。
2. 无界面的 Spool Server 可在本机停服后执行
   `spool-server config set --relay-egress=true`，再正常启动；也可使用
   `spool-server serve --relay-egress=true`。`--relay-egress=false` 撤销授权。
3. 在 **Relay 管理 → 公网连接 → FCM 出站** 中选择该在线服务器并保存。
   未授权或旧版服务器不可选。选择 **Relay 直接连接** 恢复原有方式。

出站授权只属于当前 Relay 来源（协议、主机和端口）。更换来源后必须重新授权；
切换失败或恢复监听配置不会还原旧授权。

通道复用 Server 主动建立的 Relay 连接，不需要 Server 额外开放公网端口。
两端仅允许连接 `oauth2.googleapis.com:443` 和 `fcm.googleapis.com:443`。
出站节点检查 TLS 握手的服务名，只连接解析并验证过的公网 IP；TLS 证书与
主机名仍由 Relay 验证。出站遵循节点的系统、环境或自定义代理策略，所用代理
须允许以数字 IP 为目标的 CONNECT 或 SOCKS5 隧道；代理失败不会绕过代理直连。
获取及刷新 OAuth 令牌、Android 订阅的 validate-only token 探测和通知发送
共用所选出站节点；Firebase 客户端配置发现仍由 Relay 本地提供。

选择会持久化；未配置 Firebase 发送凭据时可以预先选择节点，但推送不会生效。
节点离线、撤销授权或注销后，推送会失败，不自动回退直连。原有有界重试及
五分钟有效期继续适用，不新增离线推送存储；出站字节不计入原生/Web/PWA 流量。
Relay 和出站服务器都需要升级；其他服务器、Android、Web/PWA 的推送接口无需变化。
如需将 Relay 降级到不支持出站选择的版本，先在新版管理页选择 **Relay 直接连接**
并保存，将设置恢复为旧版可读格式，然后再替换二进制或镜像。
出站授权属于本机管理，只在 Desktop 和本机 CLI 提供，Web/PWA 和 Android
不提供远程修改入口。

Android 订阅的路由、设备 token 和加密密钥仍保存在所属 Spool 服务器。
Relay 不持久化 Android 订阅，投递及探测时临时接收设备 token；通知加密
密钥不会发送给 Relay，也不会发送给出站节点。

## 开启通知

1. 各 Spool 服务器启用并注册到支持推送的 Relay。
2. Android 登录需要接收通知的服务器。
3. 在应用的设置中打开“通知”，开启通知，并允许 Android 系统权限。
4. 通知设置独立整页显示总开关、系统权限，以及“已添加的服务器”和“互信服务器”
   两组状态。每台服务器可单独关闭通知，不影响其他服务器。
5. 点按“通知类型与声音”中的任务结果、待审批或聊天消息，进入对应的 Android
   通知频道，设置声音、振动与锁屏显示。设备不支持打开频道时，会改为打开应用级通知设置。
   三个频道全部关闭时，服务器订阅仍会保留，但不会显示系统提醒。

已登录的服务器会分别登记订阅，不要求当前选中该服务器。登记时，Relay 会让 FCM
验证该设备的 token 及发送权限，但不会发送测试通知。App 会定期确认订阅；
如果 token 在 App 不运行时轮换，App 会在下次启动并恢复连接后更新订阅。

互信列表中的目标不会仅因被发现而订阅。手机打开目标、完成目标登录后，才会
独立向该目标服务器登记；目标登录有效且来源账号仍拥有访问权限时才能续订。
互信来源账号、权限或目标登录变化会停止对应订阅。通知页面显示互信来源和
当前状态，不会为了显示设置而主动登录或订阅尚未打开的目标。

逐服务器通知开关只影响这台手机，保存后会立即停用该服务器的本地接收路由；
在线时撤销服务端订阅，离线时保存待撤销路由。同一服务器和账号恢复登录后会重试，
即使换了连接线路。对于升级前只记录了原地址的订阅，仍需通过原线路完成清理。
总开关关闭后会停止所有服务器通知，逐服务器的选择保留，重新开启时继续使用。

退出账号、删除或停用服务器、关闭通知时，App 会立即停用对应的本地接收路由。
如果无法通知服务器，App 会保留待撤销的路由标识，在恢复同一服务器及账号的有效登录后重试，
不会为此保留已删除服务器的登录凭据。服务端登录退出及会话到期也会撤销订阅。

## 投递与隔离

- Spool 在发送前重新检查登录、账号状态、会话参与关系和审批控制权限。
- Relay 只通过已注册 Spool 服务器的签名请求提供客户端配置，Android 需要先登录该服务器。
  Firebase 客户端参数不是发送凭据；Relay 不会返回服务账号 JSON。`/v1/push` 同样要求服务
  器注册凭据和服务器身份签名；手机配对用的准入 token 不能用于发送。
- 每个服务器/账号订阅使用独立的随机路由和 AES-256-GCM 密钥。Relay 和 FCM
  只收到加密载荷；聊天正文不包含在推送中，通知显示发送人和新消息提示。
- Android 校验接收账号、路由、事件 ID 和有效期；相同事件仅提醒一次，旧状态
  不覆盖较新的通知。当前正在查看的服务器/会话不弹通知，其他服务器独立提醒。
- 点击通知先切换服务器并恢复相应登录，再打开会话或聊天；旧账号或已删除路由
  的点击不能进入其他账号。打开对应会话会清除该会话的系统通知。
- 推送使用独立于 Web Push 的有界队列，并发投递不会等待其他设备完成重试。
  每台设备的同一事件最多尝试三次；遇到 Relay 限流时按 `Retry-After` 延后，只在
  事件仍有效时发送。订阅探测有独立的限额。FCM 返回 `UNREGISTERED` 时删除对应的
  服务端订阅；不把凭据或供应商错误正文写进日志。

## 交付范围与限制

FCM 数据消息使用高优先级、五分钟 TTL，客户端接收后立即显示通知；仍受 Google
服务、Android 调度、用户关闭频道或强制停止应用等条件影响，不保证每条必达。
服务端重启会丢弃发送队列，现有会话事件保留机制也仍是五分钟、最多 128 条的
内存缓冲。本功能不提供长期离线事件归档。

私聊/群聊继续沿用现有在线投递语义：服务端没有新增消息历史或离线排队，临时群组
也没有改为持久化群组。只为现有成功产生的消息事件投递通知；FCM 不会使原本返回
“用户离线”的消息自动变成可发送。完整离线聊天需要另外实现消息存储、群组持久化
和补拉 API。点击通知可能只能打开聊天，无法恢复进程退出前的临时消息历史。

## 验证

单元/集成验证不使用真实 Firebase 凭据，使用可注入的 FCM 发送端和 HTTP 边界，
覆盖配置发现、签名、跨账号权限、退出撤销、失效 token、加密线协议、跨服务器点击和
Android 系统频道。真实端到端验收应在两个不同 Firebase 项目的 Relay 上部署，并用
同一个 APK 在有 Google Play 服务的设备上测试并行订阅、后台收件、进程被回收、
账号退出和 token 轮换。
