# Design: FCM push notification — device registry + offline fallback

**Ngày:** 2026-08-12
**Trạng thái:** Approved (chờ user review spec)

## Bối cảnh

Hệ thống muốn gửi push notification cho **user**, nhưng FCM chỉ nhận **device token**.
Khoảng cách giữa hai thứ đó phải do ứng dụng tự lấp — và đó chính là loại việc
Pipewave đã làm sẵn cho WebSocket (`UserID` → nhiều `InstanceID`, đa node).

Thiết kế này bổ sung lớp danh bạ tương đương cho push: `UserID` → nhiều FCM token,
kèm khả năng **tự đẩy FCM khi user không có connection nào đang hoạt động**.

### FCM không có khái niệm "gửi cho user" — đây là kết luận đã verify

FCM v1 (`POST https://fcm.googleapis.com/v1/projects/{projectId}/messages:send`) có
đúng **3 target**, là một protobuf `oneof`, tất cả đều device-centric:

| Target | Ý nghĩa |
|---|---|
| `token` | Một registration token = một app instance |
| `topic` | Mọi instance đã subscribe topic |
| `condition` | Biểu thức boolean trên topic, tối đa 5 topic |

Không có target nào theo user. Tài liệu chính thức
([Best practices for FCM registration management](https://firebase.google.com/docs/cloud-messaging/manage-tokens))
nói thẳng đây là trách nhiệm của server ứng dụng:

> *"An important role for the server is to keep track of each client's registered
> token and keep an updated list of active tokens."*

> *"We strongly recommend saving the token to your app server alongside a timestamp
> whenever it is uploaded."*

Hai lối tắt tưởng chừng dùng được đều là ngõ cụt:

- **Device group** (`notification_key`): tối đa **20 device/group**, và API quản lý
  group nằm trên legacy HTTP API mà Google **ngừng hỗ trợ từ 20/06/2024**;
  `sendToDeviceGroup()` đã bị xoá khỏi Admin SDK.
- **Topic per-user** (`user_<id>`): subscribe xảy ra **ở phía client và không cần xác
  thực** — bất kỳ ai cũng subscribe được `user_12345`. Google định vị topic cho
  "publicly available information like weather alerts".

**Kết luận: tự giữ mapping user → token là cách Google thiết kế, không phải workaround.**

## Hiện trạng (code)

### Những gì đã có sẵn và dùng lại được

- `UserID` là first-class, tách bạch với `InstanceID` —
  `export/types/auth.go:9-17` (`WebsocketAuth`).
- `CheckOnline` = `CountActiveConnections(userID) > 0` —
  `core/service/websocket/mediator/service/1.check_online.go:9-15`. **Đây là hàm ta
  dùng làm định nghĩa "offline", không cần viết mới.**
- Send path đã biết lúc nào không giao được:
  `core/service/websocket/broadcast-msg-handler/1_send_to_user.go:16-20` log
  "no sessions found for user, dropping message" — đúng chỗ để chèn fallback.
- `RepositoryAdapter` (`core/repository/0.all_repo.go:7-15`) đã pluggable
  (DynamoDB + Postgres), theo pattern có sẵn để thêm store thứ tư.
- `inspect_token` đã trả `UserID` (`export/types/fns.go:10`) — dùng để xác thực
  request đăng ký device.

### Scaffolding chết cần dọn

Có người đã thiết kế việc này trước và bỏ dở:

- `export/types/config_child.go:414-425` khai báo 7 tên bảng: `FCM_DEVICE`, `GROUP`,
  `USER_GROUP`, `NOTI_CONTENT`, `G_NOTI`, `U_NOTI`, `NOTI_TIME_BUCKET`.
- `provider/dynamodb/client.go:53-79` **thực sự tạo bảng `fcm_device`**
  (PK `UserID`, SK `InstanceID`, GSI `FcmDeviceTokenIndex`).

**Không có entity, không repository, không một dòng code nào đọc/ghi chúng.** Phía
Postgres không có gì tương đương.

### Các gap thật sự (không phải permission)

1. **Không có event "user offline hoàn toàn"** — close hook là per-connection và
   node-local (`core/service/websocket/1.server_type.go:41-51`); không gì đếm số
   connection còn lại.
2. **Không có device/platform trên connection** — `WebsocketAuth.Metadata` tới được
   server nhưng **bị bỏ trước khi ghi DB**; `AddConnection()` không nhận metadata.
3. **Payload là `[]byte` opaque, `msgType` tự do** — không có model title/body để map
   sang notification FCM.
4. **JS SDK chưa có service worker** — không dùng Notification API ở đâu.
5. **InstanceID không bền vững** — JS SDK sinh ngẫu nhiên mỗi lần load trang
   (`packages/core/src/external/pipewave/websocket-api.ts:21-24`, `randomString(8)`,
   không ghi localStorage).

## Quyết định thiết kế

### 1. "Offline" = `CountActiveConnections == 0`

Chấp nhận đẩy push cho user đang **temp-disconnect** (mạng chập chờn, chưa hết TTL).

Lý do chấp nhận: phân biệt chính xác "offline hẳn" với "mất kết nối tạm" đòi hỏi một
last-connection-close event đồng bộ đa node — vốn là phần khó nhất của bài toán, và
vẫn racy. Đánh đổi ở đây là **có thể thừa noti**, không phải thiếu noti. Với người
dùng, thừa một noti khi vừa mất sóng dễ chấp nhận hơn là mất noti.

Hệ quả: gap (1) ở trên **không cần giải quyết** — dùng lại `CountActiveConnections`.

### 2. Push là option của `SendToUser`, mặc định TẮT

Không truyền `push` → hành vi hiện tại **không đổi một chút nào**. Tính năng này
backward-compatible tuyệt đối.

### 3. Key bảng device theo `fcm_token`, không theo `(UserID, InstanceID)`

Đây là **khác biệt có chủ ý** so với scaffolding cũ.

FCM token của một browser **giữ nguyên** qua các lần reload, trong khi InstanceID
**sinh mới mỗi lần load trang**. Nếu key theo `(UserID, InstanceID)`:

```
User mở lại tab 10 lần
  → 10 row, cùng 1 fcm_token
  → 10 HTTP request tới cùng 1 browser
  → user thấy 10 notification giống hệt nhau
```

Key theo token thì upsert tự nhiên khử trùng: 10 lần reload = 1 row = 1 push.

Lợi ích thứ hai, về bảo mật: cùng browser, user A logout → user B login sẽ nhận
**cùng FCM token**. `Upsert` ghi đè cả `user_id` nên token đổi chủ đúng cách. Nếu key
theo `(UserID, InstanceID)` thì row cũ của user A còn lại, và **user B sẽ nhận noti
của user A** — lỗi bảo mật kinh điển của push.

### 4. Pipewave tự gọi FCM, nhưng không bundle Firebase SDK ở client

Server giữ service account và tự gọi `fcm.googleapis.com`. Client thì tự lấy token
bằng Firebase JS SDK của app rồi đưa chuỗi token cho Pipewave — giữ
`@pipewave/core` zero-dependency và tránh khoá cứng vào Firebase.

## Kiến trúc

Ba khối tách biệt:

```
┌─ Device Registry ──────┐   ai sở hữu token nào
│  DeviceStore (repo)    │   (UserID ← fcm_token)
└────────────────────────┘
           ↑ đăng ký           ↓ tra cứu
┌─ Registration API ─────┐   ┌─ Push Dispatch ────────┐
│  POST /api/v1/devices  │   │  PushSender interface  │
│  DELETE .../{token}    │   │  + FCM implementation  │
│  JS SDK: registerPush  │   │  reap dead tokens      │
└────────────────────────┘   └────────────────────────┘
                                        ↑
                             SendToUser(..., push?)
                             chỉ khi CountActiveConnections == 0
```

**Biên giới:** `DeviceStore` không biết gì về FCM (chỉ lưu string + platform).
`PushSender` không biết gì về user (chỉ nhận `[]token`). Đúng **một** chỗ nối hai thứ
lại — hàm fallback trong send path. Thêm APNs trực tiếp sau này = thêm một
`PushSender` implementation, không đụng registry.

### Luồng chính

1. Browser xin `Notification.requestPermission()` → lấy FCM token qua Firebase JS SDK
   **của app**.
2. App gọi `pipewave.registerPushToken(token)` → `POST /api/v1/devices` kèm
   Authorization → server chạy `inspect_token` lấy `UserID` → upsert `DeviceStore`.
3. Backend gọi `SendToUser(userID, msgType, payload, WithPush(...))`.
4. Send path chạy như hiện tại. **Nếu** có `push` **và** `CountActiveConnections == 0`
   → tra `DeviceStore` theo user → gọi `PushSender`.
5. Token trả `UNREGISTERED`/`NOT_FOUND` → xoá khỏi `DeviceStore` ngay.

## Data model

### Entity — `core/domain/entities/Device.go`

```go
type Device struct {
    Token      string    // PK — unique toàn cục, Google cấp
    UserID     string    // indexed, dùng để fanout
    Platform   string    // "web" | "ios" | "android"
    CreatedAt  time.Time
    LastSeenAt time.Time // refresh mỗi lần đăng ký lại → dùng để sweep
}
```

### Postgres — `provider/postgres/migrations/004_devices.sql`

```sql
CREATE TABLE devices (
    token        TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL,
    platform     TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_devices_user_id ON devices (user_id);
CREATE INDEX idx_devices_last_seen ON devices (last_seen_at);
```

### DynamoDB

```
PK: Token (S)                    ← không còn (UserID, InstanceID)
GSI "DeviceUserIndex": UserID    ← đảo lại so với FcmDeviceTokenIndex cũ
```

Lần này Postgres có **parity đầy đủ** với Dynamo — điểm scaffolding cũ thiếu.

### Repo interface — `core/repository/device.go`

```go
type DeviceStore interface {
    Upsert(ctx context.Context, device Device) error
    GetByUser(ctx context.Context, userID string) ([]Device, error)
    Delete(ctx context.Context, token string) error
    DeleteStale(ctx context.Context, before time.Time) (int, error)
}
```

Không có `GetByToken` — không ai cần tra ngược. `DeleteStale` phục vụ sweep 30 ngày
theo khuyến nghị của Google (token không hoạt động 1 tháng bị coi là stale;
`EXPIRATION_TIME` trong sample code của Google là 30 ngày).

Store thứ tư này được thêm vào `AllRepository` bên cạnh `ActiveConnStore`, `User`,
`PendingMessageRepo`.

## API surface

### Go-embedded

```go
type PushOption struct {
    Title string
    Body  string
    Data  map[string]string
}

// Chữ ký hiện tại giữ nguyên, chỉ thêm variadic opts
SendToUser(ctx, userID, msgType string, payload []byte, opts ...SendOpt) error

// Dùng:
svc.SendToUser(ctx, "u1", "chat", payload)                        // không push (default)
svc.SendToUser(ctx, "u1", "chat", payload, WithPush(pushOption))  // fallback khi offline
```

Thêm vào `ExportedServices` (`core/delivery/module.go:49-84`):

```go
RegisterDevice(ctx context.Context, userID, token, platform string) error
UnregisterDevice(ctx context.Context, token string) error
```

### REST

| Method | Path | Listener | Ghi chú |
|---|---|---|---|
| POST | `/api/v1/devices` | **client `:8080`** | Body `{fcm_token, platform}`; auth qua `inspect_token` |
| DELETE | `/api/v1/devices/{token}` | **client `:8080`** | Cùng cơ chế auth |
| POST | `/api/v1/messages/user` | admin `:8081` | Thêm field `push: {title, body, data}` — vắng mặt = không push |

**`/api/v1/devices` là client-facing, KHÔNG phải admin API.** Đây là khác biệt so với
mọi endpoint REST hiện có (`server/restapi/mux.go:27-41` đều nằm sau Bearer API key).

Lý do: đăng ký device do **browser của end-user** gọi, không phải backend. Phải đi qua
`inspect_token` để lấy `UserID` từ chính token của user. Nếu cho client tự khai
`user_id` trong body thì bất kỳ ai cũng cướp được noti của người khác.

### Config

```yaml
PUSH:
  ENABLED: false                              # tắt mặc định
  PROVIDER: fcm
  FCM:
    SERVICE_ACCOUNT_JSON: /secrets/fcm-sa.json
  STALE_AFTER: 720h                           # 30 ngày, theo khuyến nghị Google
```

**Lưu ý khi triển khai:** env-var override hiện **không hoạt động** do bug
`pkg/koanf` đã biết (xem `README.md:14`). Vì vậy `SERVICE_ACCOUNT_JSON` phải trỏ tới
**đường dẫn file**, cấu hình qua YAML override file (`-config` flag), chứ không đặt
qua biến môi trường. Trong K8s thì mount service account key làm Secret volume rồi
trỏ đường dẫn tới đó. Không thiết kế kiểu nhét nguyên nội dung JSON vào env var —
với bug hiện tại nó sẽ không đọc được.

Container cần **egress ra `fcm.googleapis.com`** — đây là lần đầu Pipewave gọi ra một
third-party service, nên network policy có thể phải mở thêm.

### PushSender — `core/service/push/`

```go
type PushSender interface {
    Send(ctx context.Context, tokens []string, p PushOption) ([]DeadToken, error)
}
```

Trả danh sách token chết để caller reap.

## Ràng buộc vận hành từ phía FCM

Những điều này ảnh hưởng trực tiếp tới implementation:

- **`sendMulticast`/`sendAll` đã bị Google xoá** cùng batch endpoint. API hiện tại là
  **`sendEach()`**, và nó gửi **1 HTTP request cho mỗi token**, tối đa 500/lần.
  User 4 thiết bị = 4 request. Cần connection pooling.
- **Chỉ reap token khi lỗi là `UNREGISTERED`/`NOT_FOUND`.**
  `INVALID_ARGUMENT` (HTTP 400) **cũng** phát sinh khi payload sai định dạng — nếu coi
  nó là token chết thì **một payload lỗi sẽ xoá sạch token của mọi user** trong lần
  fanout đó. Phải validate payload trước khi gửi, và **không bao giờ reap dựa trên 400**.
- **Giới hạn 240 message/phút/thiết bị** (Android; iOS theo APNs). Realtime product mà
  mirror mọi event sang push sẽ đụng trần rất nhanh → cần coalesce, không push
  per-event.
- **Quota project: 600.000 message/phút.** Vượt → `429 RESOURCE_EXHAUSTED`.
- **Payload tối đa 4KB.**

## Dọn scaffolding cũ

**Xoá** khỏi `export/types/config_child.go:414-425` — 7 field không code nào đọc:
`FcmDevice`, `Group`, `UserGroup`, `NotiContent`, `GNoti`, `UNoti`, `NotiTimeBucket`.

**Xoá** khỏi `provider/dynamodb/client.go`: định nghĩa tạo bảng `fcm_device`
(PK `UserID`/SK `InstanceID` + GSI `FcmDeviceTokenIndex`), `group`, và các bảng noti.

**Thêm**: `Device` với key mới + config `PUSH:`.

**Lưu ý vận hành:** ai đang chạy DynamoDB sẵn sẽ còn bảng cũ tồn tại trên tài khoản
AWS. Các bảng này **chưa từng có dữ liệu** (không code nào ghi vào), nên chỉ cần ghi
chú trong CHANGELOG là xoá thủ công — **không cần migration script**.

## JS SDK

Package mới `@pipewave/push`, **không đụng vào `@pipewave/core`**:

```ts
import { registerPushToken } from '@pipewave/push';

const permission = await Notification.requestPermission();
if (permission === 'granted') {
  const fcmToken = await getToken(messaging, { vapidKey });  // Firebase SDK của app
  await registerPushToken(client, fcmToken);
}
```

Pipewave **không** bundle `firebase/messaging` — app tự cài, tự cấu hình
`firebase-messaging-sw.js`, tự giữ VAPID key.

### Ràng buộc web cần ghi rõ trong docs

- Bắt buộc **HTTPS** (service worker yêu cầu).
- **`firebase-messaging-sw.js` phải nằm ở root domain.**
- **iOS Safari:** cần iOS 16.4+ **và bắt buộc Add to Home Screen** (manifest
  `"display": "standalone"`). Tab Safari thường **không** nhận được push. Xin permission
  phải do user tương tác trực tiếp kích hoạt.
- **Android 13+** (khi mở rộng sang mobile sau này): cần runtime permission
  `POST_NOTIFICATIONS`.

## Error handling

| Tình huống | Xử lý |
|---|---|
| `UNREGISTERED` / `NOT_FOUND` | Xoá token khỏi `DeviceStore` ngay |
| `INVALID_ARGUMENT` (400) | **Không** xoá token — log lỗi payload |
| `429 RESOURCE_EXHAUSTED` | Backoff theo `retry-after`; không retry vô hạn |
| FCM không reachable | Log + metric; **không** làm fail `SendToUser` |
| `PUSH.ENABLED: false` nhưng caller truyền `push` | Bỏ qua im lặng + log warn |
| User không có device nào | No-op, không phải lỗi |

Nguyên tắc: **push fail không bao giờ làm hỏng luồng realtime.** Push là
best-effort fallback, không phải đường giao hàng chính.

## Testing

- **Unit:** `DeviceStore` cho cả hai backend (Dynamo qua testcontainers/local,
  Postgres qua testcontainers) — đặc biệt test upsert cùng token đổi `user_id`.
- **Unit:** logic reap — khẳng định `INVALID_ARGUMENT` **không** xoá token.
- **Integration:** `SendToUser` với `WithPush` khi user online → **không** gọi
  `PushSender`; khi offline → có gọi.
- **Integration:** đăng ký device không có auth hợp lệ → 401; không cho tự khai
  `user_id`.
- `PushSender` được mock ở mọi test — không gọi FCM thật trong CI.

## Phạm vi — những gì KHÔNG làm

- **Không** có noti content/group/scheduling (đó là notification platform, không phải
  realtime transport). Đây là lý do xoá `NOTI_CONTENT`/`G_NOTI`/`U_NOTI`/
  `NOTI_TIME_BUCKET` thay vì implement chúng.
- **Không** sửa `AddConnection`/`WebsocketAuth.Metadata` — registry sống độc lập với
  connection lifecycle.
- **Không** làm InstanceID bền vững ở JS SDK — key-theo-token khiến việc đó không cần
  cho FCM. (Vẫn nên làm riêng cho session resume, nhưng ngoài phạm vi.)
- **Không** đụng Flutter SDK ở vòng này. Lưu ý khi làm vòng sau: `pipewave_core` hiện
  là **pure Dart, không có thư mục `ios/`/`android/`** — thêm `firebase_messaging` sẽ
  đưa native dependency đầu tiên vào SDK, đúng lúc `HOW_TO_SUPPORT_ALL.md` đang định
  mở rộng sang web/desktop.
- **Không** giải bài toán "tab đang mở nhưng bị browser freeze". Lúc đó
  `CountActiveConnections` vẫn thấy connection active nên **sẽ không đẩy push**. Đây là
  giới hạn đã biết, cần ghi vào docs.

## Giới hạn đã biết

1. **Thừa noti khi temp-disconnect** — đánh đổi có chủ ý (xem Quyết định 1).
2. **Tab bị freeze không được cứu** — xem trên.
3. **Web push yếu nhất khi app đóng hẳn** — browser phải đang chạy; iOS Safari bắt
   buộc PWA.
4. **Không có resume-since-cursor trong wire protocol** — nếu sau này muốn push kiểu
   "bạn có N tin nhắn chưa đọc" thì chưa có primitive nào để đối chiếu.

## Nguồn

- [FCM HTTP v1 send guide](https://firebase.google.com/docs/cloud-messaging/send/v1-api)
- [Best practices for FCM registration management](https://firebase.google.com/docs/cloud-messaging/manage-tokens)
- [Send messages to device groups](https://firebase.google.com/docs/cloud-messaging/device-group)
- [Topic messaging](https://firebase.google.com/docs/cloud-messaging/topic-messaging)
- [FCM throttling and quotas](https://firebase.google.com/docs/cloud-messaging/throttling-and-quotas)
- [Web client setup (service worker, VAPID, HTTPS)](https://firebase.google.com/docs/cloud-messaging/js/client)
- [WebKit: Web Push for Web Apps on iOS and iPadOS](https://webkit.org/blog/13878/web-push-for-web-apps-on-ios-and-ipados/)
- [Firebase Admin Node.js SDK release notes (sendAll/sendMulticast removal)](https://firebase.google.com/support/release-notes/admin/node)
