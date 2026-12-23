# SDD ledger — plan: docs/superpowers/plans/2026-08-12-fcm-push.md

Branch: feat/fcm-push (từ main @ 5a9cc3a)
Baseline: 25 package PASS. 2 lỗi PRE-EXISTING, ngoài phạm vi, user đã đồng ý bỏ qua:
  - pkg/time-provider: 2 subtest trùng tên tự mâu thuẫn (time_provider_test.go:167,173)
  - tools/gen-i18n: build failed, non-constant format string (gen18nforvalue.go:10)
  Không tính 2 lỗi này là regression khi verify.

Tasks: 1, 2, 2b, 3, 4, 5, 6, 7 (8 task)

Task 1: complete (commits db1d235..964a170, review clean)
Task 1: minor (deferred): migrations_test.go hardcode `version != 2` -> mọi migration tương lai đều phải sửa lại dòng này. Nên đổi sang so với len(migrations) hoặc >=.
Task 1: minor (deferred): DeleteStale lệch naming convention của codebase (CleanUpExpiredConnections / CleanUpExpiredPendingMessages). Brief chỉ định vậy nên giữ, Task 2/2b phải implement đúng tên này.
Task 1: minor (deferred): Device.Platform là string trần, không có enum/value-object như voWs.WsCoreType. Validation sẽ nằm ở HTTP handler (Task 6).

Task 2: complete (commits 964a170..4025865, review clean)
  - 5/5 test PASS trên postgres testcontainer thật (verify độc lập, 4.6s)
  - Dep bump testcontainers-go core v0.40.0->v0.44.0 (bắt buộc, do thêm modules/postgres).
    Reviewer đã chạy độc lập ./pkg/queue/adapters/valkey/... -> PASS 15.8s. Controller xác nhận
    valkey là consumer DUY NHẤT còn lại của testcontainers. Rủi ro đã đóng.
  - Không có live-postgres harness trước đó; harness mới tạo theo mẫu valkey (controller chỉ định).
Task 2: minor (deferred): device_test.go:176 comment hedging về sync.Once/TestMain; harness dùng shared container (khác valkey vốn 1 container/test) - nhanh hơn nhưng là pattern mới trong repo.

Task 2b: review 1 -> 2 Important, cả hai ở DeleteStale (exprbuilder/0.5.deleter.go)
  1. err != nil branch trả deleted=0 dù chunk trước đã xoá thật. Controller đã verify contract
     tại pkg/dynamodb/recursive_batch_write_item.go:20-52 -> unprocessedItems trả kèm err. BUG THẬT.
  2. Filter LastSeenAt < cutoff không match row thiếu attribute -> lệch Postgres (NOT NULL). Latent.
  5 design decision tự quyết đều được review chấp nhận là ĐÚNG (if_not_exists CreatedAt giữ parity
  với Postgres; paginate GSI; loadDefault chỉ default Device; trả aerror thay vì panic).
  2 diagnostic "unused function" đều là FALSE POSITIVE (đã verify call site).
Task 2b: fix round 1/5 (3 addressed, 0 open — DeleteStale partial count; LastSeenAt parity; Upsert doc; commits 41db44e..7a3d42b)
Task 2b: complete (commits 4025865..7a3d42b, review clean)
  - LƯU Ý RỦI RO: repo KHÔNG có test DynamoDB nào. Cả impl lẫn 2 fix chỉ verify bằng inspection + build/vet.
    Nếu sau này dựng harness DynamoDB, 2 ca cần viết đầu tiên: (1) Upsert đổi chủ token, (2) DeleteStale đếm đúng.
Task 2b: minor (deferred): 0.5.deleter.go:154-159 dùng ErrUnexpectedDynamoDB cho ca retry-exhaustion (không phải lỗi API thật).

Task 3: complete (commits 7a3d42b..0268655, review clean)
  - Controller pre-verify firebase v4.21.0: messaging.ErrUnregistered KHÔNG tồn tại (plan sai, đã sửa
    trước khi dispatch). Chỉ dùng messaging.IsUnregistered(). SendEach + cap 500 xác nhận có thật.
  - Reap invariant PASS: chỉ UNREGISTERED mới reap; INVALID_ARGUMENT không bao giờ.
  - Reviewer trace source SDK: SendEach fan-out 50 worker nhưng ghi lại theo res.index nên
    Responses[i] <-> messages[i] đảm bảo -> KHÔNG có rủi ro reap nhầm token user khác.
  - Config surgery PASS: xoá đúng 7 field chết, GIỮ Device của Task 2b + bảng tables.Device.
  - Push wired dạng pointer + ensureNonNil -> không nil-panic khi YAML thiếu PUSH.
Task 3: minor (deferred): Send() chưa có test nào (chunking, boundary 0/500/501, index mapping,
  whole-call error path, New()). *messaging.Client không có interface seam để mock. Nếu push lên
  production traffic thật, nên thêm seam sendEachFunc rồi test.

Task 4: complete (commits 0268655..88f74be, review clean)
  - Multi-container duplication hazard: AN TOÀN, verify bằng trace toàn bộ đường pubsub dispatch.
    maybePush chỉ có ĐÚNG 1 call site (mediator). SendToUserParams không đổi -> wire-compatible.
    Không có đường nào để container remote chạm tới maybePush.
  - Best-effort: maybePush KHÔNG có return value -> không thể làm hỏng return của SendToUser (type-enforced).
  - Default OFF: `if p == nil { return }` là câu lệnh ĐẦU TIÊN -> không đọc DB khi không truyền push.
  - Reap vẫn chạy khi Send lỗi (fall-through cố ý) -> khớp với fcm.go trả dead kèm error.
  - do.Invoke v2.0.0 trả nil thật (không phải typed-nil) -> guard `== nil` hợp lệ.

*** 2 SILENT REQUIREMENT phải làm ở task sau, KHÔNG có compiler error nào ép: ***
  (1) ExportedServices.SendToUser (core/delivery/module.go:51) tự khai báo non-variadic, KHÔNG alias
      wsSv.WsService -> mở rộng WsService không lan tới. Task 5 phải tự sửa.
  (2) push.PushSender KHÔNG được đăng ký ở đâu cả (do_packages.go, pipewave.go đều không có).
      -> do.Invoke luôn miss, pushSender LUÔN nil hiện tại. Task 7 phải wire, nếu không feature chết lặng.

Task 4: minor (deferred): findUserConn đã query GetActiveConnections rồi, maybePush query lại
  CountActiveConnections -> thừa 1 round-trip + cửa sổ TOCTOU. Brief chỉ định vậy nên giữ.
Task 4: minor (deferred): TestMaybePush_NilOption_DoesNothing chỉ assert sender.calls==0; nếu xoá guard
  thì fail bằng nil-panic tình cờ chứ không phải bằng assertion. Nên thêm counter GetByUser.
Task 4: minor (deferred): happy path (offline->GetByUser->Send) và ca "user online KHÔNG nhận push"
  hoàn toàn chưa có test. activeConnRepo VỐN LÀ interface nên chỉ cần viết fake, không cần đổi production.
Task 4: minor (deferred): 0.new.go:7-8 import core/repository 2 lần (unaliased + repo); biến local `repo`
  shadow alias package -> khó đọc.

Task 5: review 1 -> spec OK, quality approved, nhưng 4 Important.
  Silent requirement (1) ĐÃ ĐÓNG: ExportedServices widened, opts... forwarded.
  Controller verify độc lập bằng compile-proof qua interface public (WithPush + RegisterDevice
  + UnregisterDevice đều compile), sau đó xoá file tạm.
  Drive-by fix `repo: d.repo` được review xác nhận đúng+đủ, đồng thời vá luôn bug nil-panic
  CÓ THẬT của CleanUp (POST /api/v1/maintenance/cleanup) tồn tại từ trước.
  4 finding -> fix round 1:
    1. /messages/user KHÔNG có test nào (controller verify: grep messages/user trong *_test.go = rỗng)
    2. Không có regression test cho bug nil repo ở CleanUp
    3. ack+push bị bỏ qua im lặng -> USER QUYẾT: trả 400 (giữ nguyên việc không hỗ trợ push trên ack)
    4. RegisterDevice không validate gì -> USER QUYẾT: validate (đường Go-embedder không qua HTTP,
       Task 6 không che được)

[Controller recon cho Task 7, thu thập trong lúc chờ fix round Task 5]
  - Client listener: cmd/pipewave-server/main.go:161 `clientSrv := ... Handler: pw.Mux()`
  - Admin listener: main.go:172 `restapi.NewAdminMux(pw, muxCfg)`
  - pw.Mux() (core/delivery/module/2.1.mux.go:7) trả *http.ServeMux SỐNG -> Task 7 đăng ký
    /api/v1/devices trực tiếp lên nó được.
  - LƯU Ý: registerHandlers() bind "/" làm catch-all. Go 1.22+ ưu tiên pattern cụ thể hơn nên
    /api/v1/devices vẫn thắng, nhưng cần verify thực tế khi wire.
  - InspectToken (export/types/fns.go:10) là inline anonymous func type, KHÔNG có named alias
    -> Task 6 phải tự khai báo type của mình (đúng như fallback trong plan).
  - Helper sẵn có trong server/restapi/respond.go: writeJSON, writeAError, writeBadRequest,
    writeUnauthorized, decodeBody.
Task 5: fix round 1/5 (4 addressed, 0 open — test /messages/user; regression test CleanUp;
  ack+push trả 400; validate RegisterDevice; commits 14b214b..55a542c)
Task 5: complete (commits 88f74be..55a542c, review clean)
  - Re-review xác nhận regression test TestServices_SetsRepo SẼ FAIL thật nếu revert `repo: d.repo`
    (nil interface -> panic -> require.NotPanics bắt được). Không phải test rỗng.
  - 9 test mới: push->opts mapping từng field, no-push->nil Push, ack+push->400,
    repo wiring guard, RegisterDevice validation (4 ca) + 3 platform hợp lệ, UnregisterDevice validation.
Task 5: minor (deferred): thông báo lỗi ErrValidateRequired/ErrValidateOneOf chung chung,
  không nói rõ param nào sai (userID hay token).

Task 6: review 1 -> NOT APPROVED. 1 Critical + 1 Important.
  2 security property CHÍNH ĐÃ VỮNG (reviewer tấn công thật, không chỉ đọc):
    - body user_id không smuggle được (probe cả key case-variant) -> struct không có field đó
    - isAnonymous check tường minh, đúng; test dùng anon-id KHÁC RỖNG nên bắt được regression
  CRITICAL: inspect==nil -> panic ở endpoint KHÔNG xác thực, internet-facing (devices.go:88).
    Controller verify: CẢ 3 call site InspectToken khác đều guard (1.issue_tmp_token.go:42,
    3.long_polling.go:182, 4.long_polling_send.go:31). Đây là phá vỡ convention.
  IMPORTANT: DELETE /api/v1/devices/{token} cho user XOÁ TOKEN NGƯỜI KHÁC. Reviewer chạy thật:
    alice xoá token bob -> 200. Controller verify nguyên nhân đồng nhất ở CẢ 2 backend
    (postgres WHERE token=$1; dynamo tokenKey đơn thuần) -> KHÔNG có user predicate.
    Đây là THIẾU SÓT TRONG PLAN của controller, không phải lỗi implementer.
    -> USER QUYẾT: sửa hẳn, thêm userID vào UnregisterDevice + DeviceStore.Delete (đụng Task 2/2b/5/6).
    Lưu ý: reapDeadTokens ở mediator cũng gọi Delete -> phải update, không được làm hỏng reaping.
Task 6 -> chuyển tiếp cho Task 7 (reviewer flag): /api/v1/devices KHÔNG có rate limit, mà mỗi
  POST lại kích hoạt 1 webhook inspect_token đồng bộ về backend khách -> vector khuếch đại.
  Tiền lệ: /issue-tmp-token ĐÃ có ipRateLimiter vì đúng lý do này
  (core/service/websocket/mediator/delivery/0.new.go:61, ip_rate_limiter.go:20).
  VƯỚNG: ipRateLimiter là unexported ở package delivery -> server/restapi không dùng lại được.
  Task 7 phải quyết: export nó, viết bản mới trong restapi, hay chấp nhận rủi ro và ghi vào docs.
Task 6: fix round 1/5 (4 addressed, 0 open — nil inspect guard; DELETE scoped theo owner;
  decodeBody; assert registeredToken; commits 3d8dc1a..8875513)
Task 6: complete (commits 55a542c..8875513, review clean)
  - userID threaded qua 5 layer (interface -> 2 backend -> service -> HTTP -> reaper). 7 production
    call site + 3 test fake đều update, không còn chỗ nào cũ.
  - Idempotency GIỮ ĐƯỢC ở cả 2 backend: postgres 0 row != lỗi; dynamo swallow
    ConditionalCheckFailedException qua repohelper.IsConditionalCheckFailedException (errors.As,
    có test riêng), các lỗi KHÁC vẫn propagate.
  - Reaping không hỏng: token list đến từ GetByUser(userID) rồi Delete cùng userID đó ->
    predicate mới không bao giờ fail nhầm. Chứng minh bằng provenance, không chỉ bằng test pass.
  - Upsert và DeleteStale KHÔNG bị scope nhầm theo user (đã verify riêng) - đúng, vì DeleteStale
    phải quét mọi user và Upsert phải cho token đổi chủ.
  - Nhánh conditional DynamoDB: reviewer tự tin ~90% qua inspection (attribute name khớp 2 đầu,
    helper có test, pattern giống active_conn đã chạy production). Rủi ro còn lại chỉ là ngữ nghĩa
    DeleteItem trên item không tồn tại; nếu sai thì hậu quả chỉ là lỗi thừa khi unregister 2 lần.
Task 6: minor (deferred): decodeBody VẪN nhận trailing garbage ({...}{...} -> 200). Reviewer verify
  thực nghiệm. Đây là gap TOÀN PACKAGE (cả 6 call site), thuộc respond.go, không phải endpoint này.
  Cái switch sang decodeBody thực chất được lợi ở DisallowUnknownFields (user_id smuggle -> 400).
Task 6: minor (deferred): repo KHÔNG có test DynamoDB nào (pre-existing, không phải regression).

Task 7: review 1 -> NOT APPROVED. 2 CRITICAL + 2 Important.
  Phần TỐT được review ghi nhận: throttle chạy TRƯỚC authenticate (chứng minh bằng inspectCalls==2
  cho 3 request -> request bị chặn không tốn webhook); tránh bẫy aerror.RateLimitExceeded nằm ở
  dải 403 (viết 429 tường minh); move ip_rate_limiter logic BYTE-IDENTICAL, /issue-tmp-token
  không đổi hành vi; test routing-precedence thật (assert catchAllHit==false, không chỉ status).
  CRITICAL 1: deviceMux mount TRỰC TIẾP nên KHÔNG qua WsMiddlewares -> mất CORS + RequestID.
    Controller verify: corsMiddleware short-circuit OPTIONS ở 2.2.middleware.go:58, nhưng deviceMux
    chỉ đăng ký POST + DELETE (devices.go:91-92) -> preflight ăn 405 từ ServeMux, KHÔNG có
    Access-Control-Allow-Origin. Browser KHÔNG GỌI ĐƯỢC endpoint vốn sinh ra cho browser.
    Live check của implementer không thấy vì không gửi header Origin.
  CRITICAL 2: di.go hứa "fail loudly" nhưng consumer duy nhất vứt error:
    `pushSender, _ := do.Invoke[...]` (0.new.go:38). PUSH.ENABLED=true + path sai -> container
    chạy ngon, không bao giờ push. validate() chỉ check path khác rỗng, không check load được.
  IMPORTANT: registry SenderBuilder + init() + blank import -> nên gộp thành fcm.NewDI (fcm đã
    import push nên không cycle). PushT.validate() vốn panic mọi provider != "fcm" nên tính
    provider-agnostic là thừa. Nếu giữ registry thì BẮT BUỘC thêm sync.RWMutex.
  IMPORTANT/MINOR: README "behaves exactly as before" nói quá (task này mount 2 route public
    vô điều kiện + thêm 2 panic validation); example YAML thiếu block EXTRACT_HEADER/CORS dù
    docs bảo set; thiếu header Retry-After cho 429.
Task 7: fix round 1 bị NGẮT giữa chừng do API connection error (không phải lỗi agent).
  State lúc ngắt (controller assess, work UNCOMMITTED nhưng build+vet sạch):
    ĐÃ XONG: gộp registry -> xoá core/service/push/di.go + di_test.go, tạo fcm/di.go,
             do_packages.go:61 = do.Lazy(fcm.NewDI); CRITICAL 1 đã fix
             (main.go:199 wrappedDeviceMux := pw.WsMiddlewares(deviceMux)).
    CÒN LẠI: xoá blank import thừa do_packages.go:37; CRITICAL 2 CHƯA làm; 3 minor;
             test của di_test.go đã xoá cần có nhà mới dưới fcm.
  -> Resume cùng agent (lỗi hạ tầng, không phải lỗi lập luận), không escalate model tier.
Task 7: fix round 1/5 (C1 CORS wrap, C2 fail-loudly, gộp registry, 2 minor; commits 8169cd7..3e3b0a9)
Task 7: fix round 2/5 (2 addressed, 0 open — regression test CORS; README nói quá; commit 8b4fa7c)
  - Re-review round 1 phát hiện: C1 fix ĐÚNG nhưng KHÔNG có test nào (grep access-control/preflight
    trong *_test.go = 0 toàn repo); M2 README chưa hề sửa (nạn nhân của 2 lần agent chết giữa chừng).
  - Round 2: TestWsMiddlewares_DeviceMux_CORS (3 subtest) - implementer đã sanity-check bằng cách
    gỡ wrap -> test FAIL (405, không có ACAO) -> khôi phục -> PASS. Test thật sự bảo vệ được fix.
  - IMPLEMENTER SỬA LƯNG CONTROLLER: tôi nói "DEVICE_IP_RATE: 0 giờ panic" -> SAI.
    Verify lại: cả 2 entry point (1.from_yaml.go:59-60, 1.from_go_struct.go:10-11) gọi
    LoadDefault() TRƯỚC Validate(), nên 0 bị ghi đè thành default 2, không panic.
    Chỉ rate âm hoặc burst < rate mới panic. Implementer đúng khi KHÔNG đưa claim sai vào README.
Task 7: complete (commits 8875513..8b4fa7c, review clean)
Task 7: minor (deferred): Retry-After: "1" hardcode, không suy ra từ DEVICE_IP_RATE -> khuyên sai
  khi rate < 1 req/s.
Task 7: minor (deferred): DeleteStale/STALE_AFTER VẪN chưa có caller -> row device tích luỹ vô hạn.
  Trên DynamoDB DeleteStale là full Scan nên càng để lâu càng đắt. Đã ghi rõ trong README + YAML.

*** TỒN ĐỌNG TRƯỚC KHI MERGE: Docker daemon máy này CHẾT (docker info treo vô hạn) nên
    2 package testcontainer CHƯA chạy được ở giai đoạn cuối: core/repository/impl-postgres/device
    và pkg/queue/adapters/valkey. Chúng ĐÃ PASS ở giai đoạn đầu session và không commit nào sau đó
    đụng tới (verify bằng go list -deps). Vẫn cần chạy `go test ./...` trên máy có Docker. ***

=== FINAL WHOLE-BRANCH REVIEW (5a9cc3a..8b4fa7c, 14 commit, 60 file) ===
Verdict: NEEDS CHANGES -> 2 việc (~30 dòng). CẢ 7 LOAD-BEARING INVARIANT ĐỀU ĐỨNG VỮNG:
  1. push default OFF, không đọc DB trên hot path
  2. best-effort (maybePush không có return value -> type-enforced)
  3. chỉ UNREGISTERED mới reap (allowlist, không phải denylist)
  4. không push trùng đa container (maybePush đúng 1 call site; SendToUserParams không mang push)
  5. device ownership đúng ở CẢ 3 tầng (HTTP/service/repo)
  6. anonymous bị chặn bằng cờ isAnonymous, không phải check rỗng
  7. row key theo token
Fix wave (1 lần duy nhất, commit 6bbebcd):
  - Test pin invariant CreatedAt khi đăng ký lại (parity PG/DDB trước đó chỉ giữ bằng comment)
  - Wire DeleteStale vào CleanUp -> PUSH.STALE_AFTER hết inert
Re-review fix wave: cả 2 ADDRESSED, không có breakage mới. READY TO MERGE.
  - Reviewer tìm thêm đường tôi chưa nêu: PushT.validate() KHÔNG chặn STALE_AFTER ÂM, và
    loadDefault() chỉ thay giá trị 0 -> guard runtime `<= 0` ở get_service.go:59 là hàng phòng
    thủ DUY NHẤT chống xoá sạch bảng device. Guard bắt đúng.
  - aerror.Append double-count (shared/aerror/2_aerro.go:59) xác nhận CÓ THẬT nhưng pre-existing,
    chỉ sai con số trong message, không sai phân biệt success/failure. Sweep thứ 3 không làm tệ hơn.

*** ĐIỀU KIỆN DUY NHẤT TRƯỚC/NGAY SAU MERGE: chạy `go test ./...` trên máy có Docker để thực thi
    TestUpsert_ReRegistration_PreservesCreatedAt (viết xong nhưng CHƯA BAO GIỜ chạy) + 2 package
    testcontainer. Docker máy này chết suốt giai đoạn cuối. ***
