# Changelog

All notable changes to Calico are documented in this file. Each release includes a dedicated **Client / API Changes** section for downstream web, desktop, and mobile client developers.

---

## v0.0.1 (2026-12-16)

- Calico 首版基于上游 v0.4.13（原作者 lihuanyu0w0，commit `c3657dfbc278fd0e827c6b88362a7c0bfeb84aa0`）独立演进。项目名、模块路径（`github.com/bibibox/calico`）、文件与目录统一更名为 Calico，版本号重置为 v0.0.1。

## 上游历史（原作者 lihuanyu0w0）

以下为上游 v0.4.13 及之前的变更记录，其中名称、路径与链接等标识按新命名 Calico 展示。

## v0.4.13 (2026-12-15)

### Highlights

- **Declarative Read-Only Message Actions for Local Plugins (`#37 by @DzAvril`) (`docs/plugin-message-actions.md`, `internal/calico/{local_plugins.go,local_plugins_compat.go,local_plugins_message_actions.go,local_plugins_probe.go,local_plugins_validate.go}`, `web/{bundle.go,css/01-conversation-composer.css,js/{02-sidebar-routing.js,05d-message-actions.js,06-super-render.js,07c-local-plugins.js}}`, `docs/demo/`)**:
  - Added a declarative `message_actions` slot for local plugins (up to 4 read-only actions per plugin via `plugin.json` or `status_cmd` override), exposed through `GET /api/super/plugins` and served over the existing authenticated loopback plugin proxy (`/plugins/<id><path>`).
  - Rendered native chat action buttons, batched topic summary badges (up to 64 topics per request, 10s/30s adaptive polling, resumed on chat activation), and anchored plain-text detail panels (ID-only requests with zero message text/metadata leakage, 256 KiB / 10s cap, no scripts/markup/redirects, immediate retry on failure, viewport-clamped scroll tracking).
  - Ignored unknown future action fields at runtime while warning in `calico plugin validate` (failing with `--strict`) and flagging `message_action_added` / `message_action_changed` / `message_action_removed` in update confirmation previews.
- **Local Plugin Update Metadata Self-Heal & Opt-In Safe Auto-Update (`internal/calico/{cli_plugin.go,local_plugins.go,local_plugins_install.go,local_plugins_lifecycle.go,local_plugins_ops.go,local_plugins_probe.go,local_plugins_updates.go,store.go,super.go,super_loop.go,superapi.go,superapi_settings.go}`, `web/{css/04-integrations-peers.css,i18n.js,js/{07a-automation.js,07c-local-plugins.js,10-inbox-timers-settings.js}}`, `docs/demo/`)**:
  - Atomically self-healed stale plugin `.meta.json` records whenever installed plugin contents already match upstream byte-for-byte.
  - Added opt-in silent safe background auto-updates (`Settings.plugin_safe_auto_update`, default `false`, configurable via `calico plugin auto-update [on|off] [--json]` and Web UI) that only apply compatible managed plugin updates with zero command, permission, sidebar, or message-action changes and defer service/bridge restarts while workers are active.
- **Feishu Feedback-Group Thread Follow-Up (`#33 by @patric-lynn`) & Attached Images on Decision Cards (`#38 by @DzAvril`) (`internal/calico/{feishu_inbound.go,feishu_outbound.go,feishu_ws.go,feishu_card_images.go,feishu_card_sanitize.go,feishu_cards.go,feishu_media_callback.go,integration.go,super_outbox.go,db.go,store.go}`, `web/{i18n.js,js/07b-integrations.js}`, `docs/demo/`)**:
  - Added an opt-in `feedback_thread_follow_up` toggle (`#33`, thanks `@patric-lynn`, default `false`) for explicitly allowlisted read-only feedback groups (`feedback_chat_ids`), tracking participated threads (`thread_id`, `root_id`, and `ReplyFeedbackGroup` IDs) in a bounded 500-entry in-memory LRU cache with a non-sliding 24h TTL while strictly isolating feedback threads from full-privilege owner work groups, clearing state on `appSwitched`, and hardening self-loop guards (`sender_type == "app"`, empty-text `sentCards`, locked `isOwnSentMessageLocked`).
  - Uploaded explicit attached images onto immediate and batched Feishu decision cards (`#38`, thanks `@DzAvril`), persisting `integration_messages.image_keys` in SQLite so uploaded keys are reused when updating resolved cards, keeping controls usable on preview failure, improving HEIC signature and opened-file checks, preserving code spans/fences with alt-text previews, enforcing a shared upload deadline, and skipping stale fallback notices for decisions resolved mid-upload.
- **Quick Hub Switcher, Bidirectional Registration & Dynamic PWA Manifest (`internal/calico/{hub.go,hubs.go,server.go}`, `web/{index.html,i18n.js,css/{03-responsive-views-pickers.css,07-header-onboarding-sidebar.css},js/{02-sidebar-routing.js,11-sessions-prefs-devices.js,15-drawer-shell-sidebar-dock.js}}`, `docs/demo/`)**:
  - Added a quick Hub switcher with a clean borderless trigger (removing the duplicate current-hub tag and stale `hubPairedOrigins` cache), bidirectional Hub registration via `POST /api/hubs/register`, and dynamic `GET /manifest.webmanifest` naming (`Calico · <alias>` with ≤16-rune `short_name`, ETag, and `Cache-Control: no-cache`) so installed PWAs distinguish multiple Hubs cleanly.
- **Inline Message Citations (`[label](#eID)`), Message Cite Button, `#` Autocomplete & Single-Slot Jump-Return (`internal/calico/cli.go`, `web/{index.html,i18n.js,css/{00-tokens-layout.css,01-conversation-composer.css,06-rich-rendering-motion.css},js/{01-auth-state-notify.js,02-sidebar-routing.js,04d-calico-chat-paging.js,05b-calico-chat-render.js,06-calico-asks-compose.js,06-super-render.js,06-super-scroll.js,06a-pending-queue.js,14-files-lightbox.js,19-markdown-visuals.js,20-input-menus-boot.js}}`, `docs/demo/`)**:
  - Rendered Markdown `[label](#eID)` inline citation pills that jump to cited messages and arm a single-slot jump-return pill to bounce back to the exact reading position, paired with concise `ROUTER.md` citation guidance (`≤2/msg`, meaningful 4–10 character labels, skip adjacent turns).
  - Added a Cite button to message action bars and a `#` inline citation autocomplete popover in the composer.
- **Structured External Quotes Above User Bubbles (`internal/calico/{cli.go,memory.go,msg_lifecycle.go,store.go,super_delivery.go,super_outbox.go,super_quotes.go,super_topics.go,superapi_chat.go,updates.go}`, `web/{i18n.js,css/{01-conversation-composer.css,02-drawers-files-lightbox.css},js/{04d-calico-chat-paging.js,05b-calico-chat-render.js,06-super-render.js,14-files-lightbox.js,17-thread-drawer.js}}`, `docs/demo/`)**:
  - Allowed chat bridges and `calico say` to pass structured `quote: { who, text }` separately from the user message body (`Entry.Re`, zero schema migration, up to 4,000 runes), delivering intact `[Quoted message ...]` context to the Router alongside `source_context` and preserving quotes across resend, `show`, and handover history.
  - Rendered external quotes in a native pure-hairline expandable quote strip above user bubbles across both the main timeline and topic thread drawer, with a clean frameless placeholder for quote-only empty-body messages.
- **Topic Group & Topic-Scoped Cmd+K Search from Notebook (`internal/calico/{search_index.go,super_topics.go}`, `web/{index.html,i18n.js,css/{01-conversation-composer.css,03-responsive-views-pickers.css},js/{05a-calico-search.js,16-notebook.js,17-thread-drawer.js}}`, `docs/demo/`)**:
  - Added a Topics result group and topic-scoped Cmd+K search directly from the Notebook and thread drawer, preserved valid entry IDs in `addTopicAgg`, and accelerated exact-case cold `GET /api/super/topics/view?topic=...` lookups using the materialized `entries_topic_at` index before falling back to case-folded scans.
- **Thin Cold-Number Router Meter on Event Batch Header (`internal/calico/{handover.go,super_delivery.go,super_router.go}`)**:
  - Attached a concise per-turn telemetry meter (turn count, active/blocked worker counts, context usage) to the Router event batch header, scaling `ctx` against the effective handover cap `min(RotatePct%, 250K, AutoCompactWindow)` via shared `effectiveRouterRotateTokens` (falling back to the raw model window when `RotatePct < 0`, reporting `>100%` verbatim when over cap, and keeping fresh turns free of stale `ctx`).
- **Worker Reliability, Persistent Helper Settlement & Blocked Prompt Alignment (`#35` & `#36 by @DzAvril`) (`internal/calico/{background.go,chat_parsers.go,chat_stream.go,dream.go,fleet.go,models.go,super_outbox.go,super_quotes.go,super_worker_runtime.go,super_workers.go,worker_error.go,worker_gc.go,worker_process.go}`, `web/{i18n.js,js/{02-sidebar-routing.js,06-super-render.js,06a-pending-queue.js,11-sessions-prefs-devices.js,12-agent-view.js,17-thread-drawer.js,18-worker-drawer.js}}`, `docs/demo/`)**:
  - Let Codex workers settle cleanly alongside persistent helpers (`#35`, thanks `@DzAvril`: `grpc+stdio://` Code Mode Host, `mcp/server.*` / `mcp/launch.*` roots, `detect_as` profile resolution) and extended `paneHasLocalWork` / `hasBackground` to recognize CLI-subcommand MCP servers, versioned runtimes, env-wrapped servers, LSP servers, `--stdio` servers, `gitstatusd`, flag-wrapped native agents, NBSP in Claude idle prompts, and structured footer status cues while still checking descendants/siblings for real active work.
  - Aligned blocked worker labels with pending-queue visibility (`#36`, thanks `@DzAvril`), syncing worker drawer headers and footers when prompts clear or return, ignoring superseded polls, checking the last 12 lines for wrapped Codex queued follow-up questions while keeping active runs working, and excluding quoted progress from activity checks.
  - Required `calico report` in spawn collaboration footers on completion or awaiting confirmation, made `shouldAlertEmptyTurn` turn-scoped, closed structured HTTP `404` / `NOT_FOUND (code 404)` / `agy` `ERROR_MESSAGE.error` detection blindspots (at most one short retry for transient `Requested entity was not found.`), skipped `Phase="interim"` commentary so interrupted turns alert the Router via `workerTriggerError`, emitted a one-shot reminder when memory GC hibernates a never-reported idle worker, and displayed `idle (hibernated)` / `done (hibernated)` in `calico show` and `calico list`.
- **Thread Drawer Anti-Flash, iPad/iOS Mobile Viewport & Scroll Fixes, and Softer Grounding Badge (`internal/calico/super_grounding.go`, `web/{i18n.js,css/{00-tokens-layout.css,01-conversation-composer.css,02-drawers-files-lightbox.css,05-notebook-sidecard.css},js/{04-calico-chat.js,05a-calico-search.js,14-files-lightbox.js,17-thread-drawer.js,20-input-menus-boot.js}}`, `docs/demo/`)**:
  - Eliminated stale-topic flash and async open/scroll races in the thread drawer via synchronous pre-unhide rendering, sequence fencing, and cold-slice hydration.
  - Fixed iPad search list touch scrolling and soft-keyboard viewport bounds (dropped resting 3D transform wrappers, isolated vertical touch scrolling across `.ss-list`/`.np-body`/`.auto-body`/`.cite-suggest`/`.dp-body`, propagated wide `--kb-top`/`--kb-inset` to `#super-search`, downgraded tablet `.notepane` containment to avoid WebKit scroll-tree freezes, preserved `#super-search-list` scroll offset across refreshes, and added upward-swipe disarm + 4px deadzone to the CriOS pull-to-refresh guard).
  - Fixed narrow iOS PWA viewport height inflation after keyboard dismissal (`max(innerHeight, visualViewport.height)` + `scrollTo(0, 0)` reset), added a subtle 10px pure-CSS `.calico-top::after` bottom fade, and softened grounding badge visuals (`--fg-3`, monochrome info-circle icon, neutral labels `基于上下文` / `基于 Calico 记忆` and `From context` / `From Calico memory`, kept visible during desktop scroll-freeze, narrowed CJK ordered list marker stripping).

### Client / API Changes

- **Quick Hub Registration & Dynamic PWA Manifest (`POST /api/hubs/register`, `GET /manifest.webmanifest`) — additive, backward compatible**:
  - Added `POST /api/hubs/register` accepting `{name, url, token, key?}` (up to 64 hubs, deduplicated by normalized URL, rejecting self-registration) and returning `{ok, existed, hub: {key, name, url}}`.
  - `GET /manifest.webmanifest` dynamically injects `name` (`"Calico · <alias>"`) and `short_name` (≤16 runes) with `ETag` and `Cache-Control: no-cache` when a Hub machine alias is configured.
- **Structured External Quotes (`POST /api/super/say`, `GET /api/version`, `calico say`) — additive, backward compatible**:
  - `POST /api/super/say` accepts optional `quote: {who, text}` when `re`/`reply_to` is empty (`re`/`reply_to` takes strict precedence when both are supplied; allows empty `text` when `quote.text` is non-empty for non-pick messages) and stores it in existing `Entry.Re` (`entry: ""`, `excerpt: false`, up to 4,000 runes).
  - `GET /api/version` adds `capabilities: ["external_quote"]` on Hub responses.
  - `calico say` CLI adds optional `--quote-who` and `--quote-text` flags.
- **Declarative Local Plugin Message Actions (`plugin.json`, `status_cmd`, `GET /api/super/plugins`, `/plugins/<id><path>`, `LocalPluginUpdateDiff`, `calico plugin validate`) — additive, backward compatible (`#37 by @DzAvril`)**:
  - Plugin manifests and `status_cmd` JSON accept optional `message_actions` (up to 4 read-only items with `id`, `title`, optional `title_zh`, `icon`, `scope: "message"|"topic"`, `path`, and optional `summary`); validated actions are exposed on `LocalPluginView` in `GET /api/super/plugins` when the plugin is enabled, connected, and has a valid proxied `web_url`.
  - Web clients request `/plugins/<id><path>` with header `X-Calico-Message-Action: <id>` and ID-only query parameters (`view=detail|summary`, `lang=en|zh`, `message_id` or repeatable `topic_id`, up to 64 topics for summary badges).
  - `LocalPluginUpdateDiff` emits confirmation-gated `message_action_added`, `message_action_changed`, and `message_action_removed`; `calico plugin validate` warns on unknown action fields and fails with `--strict`.
- **Local Plugin Safe Auto-Update (`Settings`, `GET/PATCH /api/super/settings`, `GET /api/super/plugins`, `calico plugin auto-update`) — additive, backward compatible**:
  - Added optional `Settings.plugin_safe_auto_update` (`bool`, default `false`) configurable via `PATCH /api/super/settings` and `calico plugin auto-update [on|off] [--json]`.
  - `GET /api/super/plugins` adds `safe_auto_update` (`bool`) on both the top-level response and `summary`.
- **Feishu Feedback-Group Thread Follow-Up (`GET /api/super/integrations`, `POST /api/super/integrations/feishu`) — additive, backward compatible (`#33 by @patric-lynn`)**:
  - Added optional `feedback_thread_follow_up` (`bool`, default `false`) on Feishu integration config to opt into mention-free follow-up replies inside participated threads of allowlisted `feedback_chat_ids`.
- **CLI Display & Internal SQLite Migrations — non-breaking**:
  - `calico show` and `calico list` text views render `idle (hibernated)` / `done (hibernated)` for hibernated workers while keeping JSON `status` values unchanged.
  - Startup automatically adds `integration_messages.image_keys` (`TEXT NOT NULL DEFAULT ''`) to reuse uploaded Feishu decision-card image keys across card updates (`#38 by @DzAvril`).
- **Breaking changes**: None.

---

## v0.4.12 (2026-12-13)

### Highlights

- **Wrapped Links in the Web Terminal (`#14 by @Tdcle`) (`internal/calico/{server.go,screen_test.go,web_term_ux_issue10_test.go}`, `web/{css/00-tokens-layout.css,i18n.js,js/{12-agent-view.js,18-worker-drawer.js}}`, `docs/demo/`)**:
  - Preserved soft-wrapped URLs across physical line wraps in the web terminal and worker drawer (`#14`, thanks `@Tdcle`): `streamPane` aligns physical `recent` and logical `recent_unwrapped` snapshots bottom-up (`screenSoftWraps`) to emit `soft_wraps` row indices on SSE `frame` events (skipping `recent_unwrapped` RPC on idle polls and retaining last known wraps across transient errors or revision mismatches), while the terminal renderer reconstructs full wrapped URLs for click/open/copy link menus and dismisses `.term-link-menu` cleanly on scroll, wheel, resize, blur, screen reset, and drawer close (with zero-rect hit guards).
- **Preserve Interactive `--opt` / `--check` Buttons in Feishu Notification Batches (fixes `#34`, thanks `@DzAvril`) (`internal/calico/{feishu_outbound.go,feishu_ws_test.go,feishu_card_topic_test.go}`)**:
  - Updated `FeishuAdapter.SendNotices` to split multi-notice batches chronologically instead of flattening everything into one static summary card (`#34`, reported by `@DzAvril`): consecutive plain notices stay merged into a single summary card, while each unresolved interactive entry (`--opt` / `--check`) flushes preceding plain notices first and delivers via `SendReply` with its own `integration_messages` mapping (`Resolved: false`) so `SyncResolved` PATCH sync remains intact.
  - Preserved `feishuOriginChain`, `suppressMention`, `Topic`, and worker labels on deep-copied snapshots under lock, skipped already-resolved entries (plus follow-up `SyncResolved` PATCHes for concurrent mid-flight resolutions), deduplicated batch entry IDs, deferred fallback-target validation until a plain summary card is actually flushed, isolated per-card delivery errors via `errors.Join`, and retried confirmed-not-delivered rate-limit errors (HTTP `429`, Feishu `99991400`/`230020`).
- **Feishu Real-Time Inbound Interactive Card Parsing & Media Placeholder Alignment (`internal/calico/{feishu_inbound.go,feishu_context.go,feishu_inbound_interactive_test.go,feishu_ws_test.go}`)**:
  - Parsed real-time inbound `msg_type="interactive"` Feishu cards (Card 1.0, Card 2.0, `i18n_elements`, markdown/`a` links, and deduplicated embedded images) via `parseFeishuInteractiveContentMeta` instead of falling back to `"[飞书 interactive 消息]"`, attempting one `im.v1.message.get` recovery fetch when an event payload is empty, malformed, or downgraded to a client-upgrade placeholder.
  - Aligned concise Chinese non-text placeholders (`"audio"` → `"[语音]"`, `"media"` → `"[视频]"`, `"sticker"` → `"[表情]"`) across direct inbound messages, group context, quoted parents, and `merge_forward` children without downloading media/sticker binaries, keeping unknown types on `"[飞书 <type> 消息]"`.
- **Notebook & Full-Stack Hot-Path Performance Sweep (`internal/calico/{notebook.go,db.go,flush_sig.go,super.go,super_outbox.go,super_search.go,super_topics.go,topic_ops.go,search_index.go,memapi.go,memory.go,local_plugins_compat.go,db_maintenance.go,peer_ingest.go,store.go}`, `web/js/{04c-calico-chat-threads.js,19-markdown-visuals.js}`, `docs/demo/`)**:
  - Eliminated `O(tasks * workers)` regex splitting in `GET /api/super/notebook` by pre-tokenizing `memory/tasks/*.md` once with a zero-alloc rune tokenizer, filtering `notebookSnapshot` to active or task-referenced workers and scheduled enabled timers, hoisting inline strippers, and memoizing per-request worker-topic resolution (`3,681 ms` → `4.55 ms` at production scale).
  - Resolved 9 confirmed production-scale bottlenecks across Hub SQLite, flush, plugins, search, and web rendering: parallelized `LocalPluginManager.Doctor` probes (concurrency `8`, `7.4x`); materialized `entries.topic` with covering index `entries_topic_at` + `entries_topic_null` for `/api/super/topics` (`11.7x` faster, `6.6x` less RAM); added partial index `triggers_entry` and in-memory lookup order for `/api/super/show/{id}` (`345x`); replaced full-JSON `sp.flush()` clones with zero-alloc `maphash` signatures (`flush_sig.go`, `3.2–4.8x` faster, `23.1x` less RAM); materialized `search_docs.chat_thread`, fused single-pass CTE count+page, and cached file watermarks for `/api/super/search` & `/api/super/memory/search` (`3.4–4.1x`); added `entries(n)` and `triggers(n)` startup indexes (`1.9x` faster `loadState`); replaced per-token regex splits with zero-alloc word scanners; and replaced `180 KB` `JSON.stringify` topic render keys in `web/js` with a 34-byte inline dual-hash plus snapshot-memoized Markdown worker regex caches (`86.6x` faster across repeated `md()` calls).
- **Steady Thinking Row Across Thread Drawer Glides, Balanced Main-Chat Bottom Spacing & iOS Standalone PWA Viewport Recovery (`web/{css/{01-conversation-composer.css,03-responsive-views-pickers.css,05-notebook-sidecard.css},js/{02-sidebar-routing.js,05c-calico-chat-motion.js,06-super-render.js,17-thread-drawer.js,20-input-menus-boot.js}}`, `docs/demo/`)**:
  - Kept `#super-working` steadily mounted in place across desktop side-by-side thread drawer open/close glides so it moves in lockstep with `#super-thread` with zero vertical jump or remount flicker, pausing phrase rotation while the thread drawer holds focus and pausing `.wk-t` shimmer during 240ms GPU glides.
  - Calibrated idle main-chat bottom clearance and divider rhythm: unified `--super-tail-clearance` at `10px` (zero jump on `#super-working` mount/hide) with `26px` idle `#super-thread` `padding-bottom` and `4px` composer top padding (`40px` idle band matching turn spacing with clear air below floating `.msg-acts`), removed cramped last-child `.msg-acts` overrides, zeroed the phantom `.say.cont .re:first-child` top offset, and balanced `.unread-sep` and `.day-sep` spacing.
  - Fixed stuck keyboard-shrunk viewport height in iOS standalone PWAs and mobile Safari (`resolveNarrowFullHeight()`): uses `max(innerHeight, visualViewport.height)`, honors orientation-matched screen height in iOS standalone PWAs, preserves `narrowBaseH` across unbroken `>100px` drops at identical width, heals stuck unfocused height on cold boot/resume/tap, and blurs/resets keyboard insets cleanly when routing from chat to mobile home so `.side-scroll` and running task lists fill the full screen.

### Client / API Changes

- **Terminal Pane SSE Stream (`GET /api/panes/{id}/stream`, SSE `frame` event) — additive, backward compatible (`#14 by @Tdcle`)**:
  - In terminal screen mode (`mode != "log"`), the SSE `frame` JSON payload (`{text, revision, truncated, cols, rows}`) adds an optional `soft_wraps` (`[]int`, omitted when empty) array of zero-based physical row indices that continue a soft-wrapped logical line from the preceding row. Downstream clients can ignore `soft_wraps` safely or use it to join wrapped URLs across line wraps.
- **SQLite Storage Migrations (internal, transparent to API clients)**:
  - Startup automatically adds materialized columns `entries.topic` and `search_docs.chat_thread` plus indexes `entries_n`, `triggers_n`, `triggers_entry`, `entries_topic_at`, and `entries_topic_null`; no HTTP/SSE/CLI schema changes.
- **Breaking changes**: None.

---

## [v0.4.11] - 2026-12-13

### Highlights

- **Swiss Newspaper Print Redesign & Lazy Bundle for Message Share Cards (`web/{share-card.js,share-card.css,index.html,i18n.js,js/20-input-menus-boot.js,share_card_test.go}`, `docs/demo/`)**:
  - Redesigned message share cards from a rounded gray-padded floating card into a full-bleed Swiss editorial broadsheet (640px logical / 1280px @2x Retina) across all 6 official coats and light/dark themes with automated WCAG ≥4.5:1 contrast verification across all 12 palettes: double-hairline masthead with a single authoritative dateline, left-aligned vermilion square-seal `问 / Q` prompt row, automatic monograph pull-quote layout for short single-reply excerpts, crisp 1px horizontal-rule rhythm across `metrics`/`table`/`steps`/`callout`/`quote`/`code` (fixing dark-mode header surface collapse, amber `WARNING` callouts, and stray step colon spacing), and a compact closing colophon with a 52px square integer-pixel QR code.
  - Completed first-screen separation by moving the `<dialog id="share-card-modal">` template and 66 modal-only bilingual i18n strings out of `web/index.html` and `web/i18n.js` into lazy-loaded `web/share-card.js`, removing boot-time modal initialization.
- **Hub-Projected Conversations, Unified Built-In Timers, Canonical Reactions & Server Read Watermarks (`internal/calico/{super_topics.go,timer_runs.go,briefing.go,reactions.go,seen.go,superapi.go,superapi_messages.go,superapi_timers.go,superapi_settings.go,ui_prefs.go,db.go,store.go}`, `web/{cache.js,js/{01-auth-state-notify.js,04-calico-chat.js,04c-calico-chat-threads.js,07a-automation.js,16-notebook.js,17-thread-drawer.js}}`, `docs/demo/`)**:
  - Served one revision-cached conversation projection (`topics` + `threads` with `entry_ids`, `parent_ids`, `worker_links`, `active_workers`, and task `progress`) from the Hub across HTTP, SSE, and on-demand historical hydration (`GET /api/super/topics/view`), keeping live worker sub-rows and task progress rings intact while removing duplicate client-side grouping.
  - Converged the 5 official routines (`morning_brief`, `weekly_review`, `stale_follow`, `proactive_checkin`, and nightly `dream`) onto one declarative built-in `Timer` registry sharing the SQLite `timers` table and `TimerRun` lifecycle with custom timers—losslessly migrating legacy `kv["routine_state_*"]` rows, keeping `proactive_checkin` `next_run` ETag-stable, removing boot-time default overwrites, and slimming `briefing.go` by ~49%.
  - Unified human `clap` and `downvote` feedback onto canonical `EntryReaction` items in `entry.reactions` (losslessly folding legacy SQLite `claps`/`downvoted` columns on open and removing the duplicate frontend reaction alias table), persisted per-pane `POST /api/seen` watermarks in SQLite with immediate SSE sync (retiring `calico.planAHerdSeen`), broadcast `POST /api/chat/read` across devices immediately via SSE, fixed single ungrouped unread rows clearing their unread dot on open, and unified settings writes behind a single field-level patch pipeline (`PATCH /api/super/settings`).
- **Worker Lifecycle Fencing, Human-First Tick Priority & Queue / Restored-Turn Recovery (`internal/calico/{worker_transitions.go,worker_snapshot.go,worker_display.go,worker_status_fsm.go,worker_error.go,worker_gc.go,super.go,super_loop.go,super_delivery.go,super_router.go,super_workers.go,super_worker_runtime.go,super_watchdog.go,superapi_workers.go,superapi_worker_stop.go,engine_switch.go,dup_opts.go,store.go}`, `web/js/{07a-automation.js,10-inbox-timers-settings.js}`)**:
  - Added immutable worker incarnation IDs (`Worker.ID`) and structured `Trigger.Meta`, centralized lifecycle transitions (`worker_transitions.go`) and single-pass display status projection (`worker_display.go`), fenced asynchronous observations, retries, GC, and prompt answers by worker generation/pane/session/turn, and deferred retry/queue cleanup until workspace close succeeds so recovery survives close failures.
  - Prioritized human message dispatch and persistence from a Hub-local snapshot ahead of round-robin bounded-deadline background worker probes; unblocked restored Router turns on ACK exhaustion and shared one verified idle boundary across dispatch, ACK, and queued engine switches; settled unavailable/stopped worker targets cleanly and retained older queued inbox triggers alongside the latest 120 events via cursor pagination (`GET /api/super/triggers?before=...`).
  - Simplified transient worker error retries onto one backoff schedule (`{5s, 15s, 45s}`), simplified task-goal preview extraction, and tightened duplicate option/spawn guards.
- **Server-Resolved Quota Display, Custom Codex Provider Support & Deterministic Core Rules (`internal/calico/{quota.go,quota_display.go,quota_pool_match.go,token_usage.go,approval.go,peer.go,peer_default_name.go,dream.go,dream_skills.go,memory.go,super_grounding.go,search_index.go,memapi.go,feishu_cards.go,lark.go,cli.go}`, `web/quota.js`, `README.md`, `README.zh-CN.md`)**:
  - Resolved quota display pools and model-scoped window references on the server (sharing matching logic with router fallback), skipped misleading OpenAI Free probes for custom `OPENAI_BASE_URL` / Codex API gateway setups, stabilized fallback pool ordering by prioritizing 7-day usage count and recency ahead of transient staleness, and switched usage-footer plugin discovery to explicit manifest keywords (`quota-footer` / `token-usage`).
  - Replaced NLP approval-button heuristics with deterministic option rules (with explicit decline guards), replaced the 61-word Dream alert scan with explicit `Attention:` / `待关注：` markers and structured Dream note metadata and skill updates, simplified default Hub display names to deterministic zero-subprocess OS identity, simplified reply grounding derivation around tool-call evidence (retaining factual/state claim filtering and worker-report relay attribution), unified `/api/super/memory/search` onto `SearchScoped`, extracted Feishu card builders into `feishu_cards.go`, removed dead legacy endpoints/fields, and defaulted `calico reply` help and README examples to single-quoted heredoc stdin (`- <<'EOF'`).
- **Ordered Snapshot Receiver, Centralized Scroll Controller, Pals & Sidebar Polish, and Web Module Split (`web/{bundle.go,css/*,js/{00-core-api-pickers.js,01-auth-state-notify.js,02-sidebar-routing.js,04-calico-chat.js,04d-calico-chat-paging.js,05a-calico-search.js,05b-calico-chat-render.js,05c-calico-chat-motion.js,06-super-render.js,06-super-scroll.js,07a-automation.js,07b-integrations.js,07c-local-plugins.js,08-peers.js,15-drawer-shell-sidebar-dock.js,16-notebook.js,17-thread-drawer.js,18-worker-drawer.js}}`, `docs/demo/`)**:
  - Routed `/api/super`, `/api/state`, and SSE snapshots through one sequence/generation-ordered receiver that defers ETag writes until snapshot commit so stale REST replies never overwrite newer SSE state; centralized main-chat scroll intents (`ScrollController`) and reading-anchor geometry with user-input smooth-scroll cancellation and exact prepend anchoring.
  - Added one-click Message (compose) and main-chat FTS5 search actions in the Pals directory alongside the 1-on-1 conversation view, indexed peer events and `re.who` in chat search with unread/inline-expand fixes, retired the obsolete 9-slice Notebook shadow morph (`16b-notebook-morph.js`) while preserving smooth GPU drawer and Notebook transitions, paired the desktop sidebar strays find icon with the hover-reveal add button (zero layout shift; both visible on touch), and split `05-calico-search.js` and `07-automation-integrations.js` into 6 focused modules (`05a`–`05c`, `07a`–`07c`).

### Client / API Changes

- **Hub-Projected Conversations (`GET /api/super`, SSE `super`, `GET /api/super/topics/view`) — additive, backward compatible**:
  - Added `GET /api/super/topics/view?entry=<id>|topic=<name>` returning ETag-cached `{"topic": SuperTopicView, "entries": Entry[]}` (HTTP `400` on missing/invalid params, `404` when not found) for historical conversation hydration.
  - `GET /api/super` and SSE `super` add optional `threads` (`[]SuperTopicView`) alongside `topics`, and extend `SuperTopicView` with structured projection fields (`entry_ids`, `parent_ids`, `worker_reports`, `worker_links`, `active_workers`, `stuck`, `focus_id`, `branch_count`, `full_title`, `preview_role`, `missing_root`, `progress`).
- **Unified Built-In Timers (`GET /api/super/timers`, `POST /api/super/timers/{id}/delete`) — additive, backward compatible**:
  - `GET /api/super/timers` adds `builtin_timers` exposing all 5 official built-in timers (`builtin:morning_brief`, `builtin:weekly_review`, `builtin:stale_follow`, `builtin:proactive_checkin`, `builtin:dream`) with `id`, `kind`, `label`, `builtin`, `enabled`, `spec`, `next_run`, `last_run`, `last_outcome`, `fire_count`, `runs`, and `config` (`routine_runs` retained for backward compatibility).
  - `POST /api/super/timers/{id}/delete` rejects built-in timer IDs (`builtin:*`) with HTTP `400`.
- **Field-Level Settings Patch (`PATCH /api/super/settings`, `GET /api/super/settings`) — additive / cleanup**:
  - Added owner/paired-browser `PATCH /api/super/settings` accepting partial top-level `Settings` JSON objects (omitted fields preserved; `null` rejected; supports `clear_fallback`). Legacy `POST /api/super/settings` and `PATCH /api/ui-prefs` remain backward compatible.
  - `GET /api/super/settings` removes the obsolete `policies` field (`State.Policies` retired).
- **Canonical Reactions & Server Read Watermarks (`POST /api/super/react`, `GET /api/super`, `GET /api/super/earlier`, `GET /api/state`, SSE `state`, `POST /api/seen`, `POST /api/chat/read`) — additive / normalization**:
  - `POST /api/super/react` now accepts human feedback kinds `clap` (`delta`, `count`, `remove`/`reset`) and `downvote` (`toggle`, `remove`), defaulting `by` to `"you"` and returning `{reactions, silent_ack, claps, downvoted, max, changed}`. Legacy `POST /api/chat/clap` and `POST /api/chat/downvote` remain as thin compatibility shims with unchanged response schemas.
  - `GET /api/super` and `GET /api/super/earlier` emit clap/downvote feedback inside `entry.reactions` instead of duplicate top-level `claps`/`downvoted` fields (legacy SQLite rows migrate losslessly on startup).
  - `GET /api/state` and SSE `state` add optional `AgentView.seen` (`bool`, `omitempty`) for viewed terminal-error panes; `POST /api/seen` persists seen pane watermarks to SQLite and broadcasts immediate SSE updates (web clients no longer read or write `localStorage` key `calico.planAHerdSeen`); `POST /api/chat/read` now bumps SSE generation for immediate cross-device sync.
- **Server-Resolved Quota Display & Plugin Usage-Footer Opt-In (`GET /api/quota`, `POST /api/quota/refresh`, `plugin.json`) — additive / refinement**:
  - `GET /api/quota` and `POST /api/quota/refresh` accept up to two repeatable `?model=<id>` query parameters and populate server-resolved `display` window references on `AgentQuota` (`{default, model_scoped, models}`) and `RecentWorkerUsage` (`{kind, pool, window, window_scoped}`).
  - Quota usage-footer discovery now requires an explicit opt-in keyword (`"quota-footer"`, `"quota_footer"`, `"token-usage"`, or `"token_usage"`) in `plugin.json` `keywords`.
- **Triggers Cursor Pagination, Structured Metadata & Worker Answer Fencing (`GET /api/super/triggers`, `POST /api/super/answer`, `Worker`, `Trigger`, `Quote`) — additive, backward compatible**:
  - `GET /api/super/triggers` accepts optional `?before=<trigger_id>` cursor, retains older `queued` rows alongside the latest 120 events (up to 240 rows per response), and returns optional `next_before` (thread and peer metadata are returned on the first page).
  - `Worker` adds immutable `id` (`string`, `omitempty`), `Quote` adds `worker_id` (`string`, `omitempty`), and `Trigger` adds structured `meta` (`map[string]string`, `omitempty`; internal `summary` stripped from inbox trigger responses).
  - `POST /api/super/answer` returns HTTP `409 Conflict` if the worker's lifecycle state or generation changed before dispatching the choice.
- **Share Card Output & Removed Deprecated / Unused Endpoints — cleanup**:
  - Message share PNG export switches to a full-bleed 640px logical (`1280px @2x`) Swiss newspaper broadsheet with a 52px square QR footer and lazy-mounted modal DOM/i18n (`web/share-card.js`, `web/share-card.css`, synced to `docs/demo/`).
  - Removed deprecated/unused endpoints `POST /api/super/apply-recommended`, `POST /api/super/later` (superseded by `POST /api/super/pin`), and `POST /api/chat/react` (duplicate alias for `POST /api/super/react`); removed unused `reversible` flag/field on `calico reply` / `POST /api/super/reply` and unused `okr` field on `GET /api/super/memory`.
- **Breaking changes**: Removed unused compatibility routes `POST /api/super/apply-recommended`, `POST /api/super/later` (use `POST /api/super/pin`), and `POST /api/chat/react` (use `POST /api/super/react`), plus unused `GET /api/super/settings` `policies`, `POST /api/super/reply` `reversible`, and `GET /api/super/memory` `okr`; clap/downvote feedback is now serialized in `entry.reactions` rather than top-level `claps`/`downvoted`; usage-footer plugins must declare `quota-footer` or `token-usage` in `plugin.json` `keywords`.

---

## v0.4.10 (2026-12-12)

### Highlights

- **Notebook Topics KISS Overhaul, Task-Topic Persistence & Visual Polish (`internal/calico/{notebook.go,super_topics.go,notebook_*_test.go}`, `web/{css/{03-responsive-views-pickers.css,05-notebook-sidecard.css},js/{16-notebook.js,16b-notebook-morph.js,17-thread-drawer.js}}`, `docs/demo/`)**:
  - Simplified the floating Notebook Topics list so clicking anywhere on a topic row opens the conversation directly—removing inline task step accordions, dual hotzones, and disclosure chevrons while preserving read-only `done/total` progress rings (higher-contrast 16% track, 12-o'clock arc, and `.is-done` checkmark at 100%).
  - Preserved task-to-topic linkage even after workers stop by parsing topic hints, entry refs (`e<num>`), and trigger refs (`#t<num>`) from `memory/tasks/*.md` (keeping unlinked standalone task files out of the conversation Topics tab), and enforced strict `worker.topic` ownership so workers with an explicit topic never attach to another topic and synthesize an active topic row when no visible thread exists yet.
  - Polished visual hierarchy across light/dark and desktop/mobile views: unified collapsed leading dots, discrete font weights (`400`/`500`/`600`), pure-text top slash tabs, single-spinner running topics (static monochrome title beacon when a `.th-wk-sub` worker sub-row carries the spinner), hover/focus-only unpinned pin reveal, deterministic priority sorting (`pinned/urgent → running → unread → subtle divider → quiet tracked tasks`, with 100% completed sunk to the bottom), and a soft bottom scroll-edge fade on the wide floating card.
- **Built-In Prompt Slimming (-54%–71%), Context-First Replies, Natural Topic Granularity & Self-Contained Guidance (`internal/calico/{cli.go,dream.go,briefing.go,handover.go,memory.go,super_delivery.go,super_router.go,super_workers.go,super_worker_runtime.go,super_watchdog.go,worker_error.go,cli_auth.go,peer.go,feishu_ws.go,feishu_inbound.go,gitforge.go,hub_restart.go,super_quotes.go,smart_pending.go}`)**:
  - Trimmed Calico's built-in prompts and runtime notifications down to concise protocol contracts and safety boundaries while removing per-turn nudges and post-hoc soft warnings: rendered `ROUTER.md` dropped from ~9.2 KB to ~4.2 KB (`-54%`), `dreamPrompt` + skill prompt to ~4.5 KB (`-67%`), routine/handover prompts by `-71%`, runtime worker notifications by `-60%`, and external channel wrappers by `-42%`; worker briefs gain a positive default local-only scope bullet in the collaboration footer.
  - Added positive, compact guidance for natural `--topic` granularity (1 closable task = 1 natural readable title without forced prefix/hyphen formats, splitting independent sub-tasks and reusing existing topics across follow-ups and wrap-up), sentence-1 context anchoring (`who/where/why`) for external/forwarded intake acks and async/delayed/topic-switch/timer updates, and **self-contained** phrasing across replies (`target/change/result`), spawn briefs, timers, and saved dream skills/notes/tasks/rules so fresh sessions can act standalone.
  - Hardened footer-less Router and worker screen-error / CLI auth-wall boundaries via a unified single-pass echo and tool-block analyzer (`analyzeCalicoInputBoundary`), preserved `LastPrompts` across hot restarts, isolated reused same-name worker generations for quotes/origins/grounding, unified 7-day open pending-card dedup across routines, and required explicit `--approve-opt` binding on mixed external approval cards.
- **Atomic Historical Topic Organization (`internal/calico/{super_topics.go,superapi.go,cli.go,store.go}`)**:
  - Added atomic topic listing and reclassification across live and cold SQLite chat history (including FTS5 refresh), workers, and timers in a single transaction, invalidating paged history cleanly via `chat_revision`.
  - Added `calico topic ls`, `calico topic mv`, and `calico topic set` with `--dry-run` preview, JSON output, and repeatable comma-separated ID flags, aligned with Dream's topic-tidying pass.
- **Silent-Dream Persistent Skill Evolution Loop (`internal/calico/{dream.go,dream_skills.go,briefing.go}`)**:
  - Separated Dream skill suggestions (`可做成 skill：` / `Skill candidates:` and `可改进 skill：` / `Skills to fix:`) from environment anomalies, parsing full lines and persisting deduplicated records in SQLite `kv["dream_skill_suggestions"]` so pending suggestions never expire silently and resolved items do not re-nag.
  - Kept nighttime dreaming strictly silent (zero messages or notifications) and surfaced pending suggestions through a standalone zero-token-gated daytime `--opt` decision card (`routine:dream_skills`) that auto-resolves on pick, reply, dismissal, or subsequent dream confirmation (`已落地 skill：` / `Skills resolved:`).
- **Hub-Synced UI Preferences, Opt-In Composer Dispatch Bar, Low-Quota Alert & Adaptive Sidebar Page-Plugin Entry (`internal/calico/{ui_prefs.go,cli_prefs.go,local_plugins.go,superapi_settings.go}`, `web/{css/*,js/*}`, `docs/demo/`)**:
  - Synced whitelisted UI appearance and copy preferences (`coat`, `phrase_pack`, `phrase_custom`, `delegate_decision_enabled`, `delegate_decision_label`, and `composer_dispatch_bar_enabled`) via Hub SQLite + SSE with strict server-side validation, silent one-time `localStorage` migration, and `calico prefs get|set`.
  - Added an opt-in composer dispatch bar showing temporary target/engine overrides and inline target quota, a non-intrusive composer low-quota alert, and a 0-CLS bottom-left adaptive sidebar page-plugin entry backed by optional validated `sidebar` manifest/status metadata (`enabled`, `title`, `path`/`url`, `icon`) with strict URL/traversal/scheme sanitization and Safari/WebKit popover fallback.
- **Feishu Card 2.0 Delegate Decision Button & Inline Reply Input (`internal/calico/{feishu_ws.go,feishu_inbound.go}`)**:
  - Added a subtle secondary `action="delegate"` button (server-side re-validated against external-approval, single-option, `--check`, quota-switch, and disabled redlines) and a compact single-line `tag="input"` (`action="inline_reply"`) element on pending `--opt` and `--check` Feishu Card 2.0 cards that atomically resolves the card and delivers a formal quoted human reply.
- **Worker Background-Job Sleep Protection, Atomic Router/Human Commits & Isolated `herdr` Lifecycle Guard (`internal/calico/{super_worker_runtime.go,super_router.go,super_delivery.go,store.go,db.go,herdr_guard.go,cli.go}`)**:
  - Protected active worker background shells and monitors from idle hibernation by detecting Claude terminal footer counts and pane-local active work descendants (rechecking after persisting hibernation intent) while keeping Claude `task-notification` events out of empty-turn false alerts.
  - Committed Router delivery attempts/checkpoints with settlements and human message receipts/queue links atomically through a shared SQLite writer while releasing `Super.mu` for batched cold-history reads.
  - Bound isolated/temporary `herdr server` runs to parent lifetime via `calico _herdr-guard` (pipe EOF + parent-PID watchdog, Linux subreaper/`Pdeathsig`, two-stage descendant reclamation, `resume_agents_on_restore = false`) without affecting persistent production `herdr-server` daemons, and added a SQLite `kv["hub_binding"]` circuit breaker preventing copied databases from relaunching historical production workers (`--adopt` / `CALICO_ADOPT_DB=1` for intentional migrations).
- **Safe Operational CLI Suite, Strict `calico reply` Quoting Guards, Cmd+K Worker Search & Performance / UX Reliability (`internal/calico/{cli.go,search.go,db_maintenance.go,super_watchdog.go,super_timers.go,integration.go}`, `web/{bundle.go,js/*,css/*}`, `docs/demo/`)**:
  - Added safe operational CLI subcommands (`calico pin`, `calico dismiss`, read-only `calico quota` & `calico engines`, and display-name-only `calico rename`), guarded `calico reply` against unquoted multi-word `--opt`/`--topic` flags splitting positional text or silently dropping unread non-empty stdin, and allowed `"max"` effort directly for `codex` / `windows-codex`.
  - Wired worker FTS5 search (`scope=worker`) into Cmd+K alongside chat search, moved 7-day `stale_follow` queries onto an indexed SQLite read, settled cancelled/ignored `TimerRun` rows terminally, added receipt-confirmed Feishu instant delivery with batch fallback, guarded watchdog post-`Esc` nudge races, surfaced `last_dream_outcome` in the Memory view, added `entry <id>` headers and `calico show` backlinks, and improved worker exit `Compacting…` cleanup plus custom-command 60s timeout diagnostics.
  - Eliminated bottom-left plugin cold-start CLS (`0.000`), stopped passive `/api/models` retry storms via per-key backoff, unified `/api/super/peers` ETag caching, moved periodic WAL checkpoints off `Super.Run` into an async goroutine, reclaimed first-screen gzip budget (`-26.7 KB gz`, stripping lazy `share-card.js`/`.css`), fixed false "Back to unread" pills after sending from the visible tail, formalized iPad keyboard single-row composer layout, and polished copy buttons and drawer resize grips.

### Client / API Changes

- **Hub-Synced UI Preferences (`GET /api/ui-prefs`, `PATCH /api/ui-prefs`, `GET /api/super`, SSE `super`, `calico prefs`) — additive, backward compatible**:
  - Added `GET /api/ui-prefs` and `PATCH /api/ui-prefs` (owner, paired browser, and paired machine tokens) returning/updating `{coat, phrase_pack, phrase_custom, delegate_decision_enabled, delegate_decision_label, composer_dispatch_bar_enabled, updated_at}` with strict field whitelisting plus `reset` (HTTP `400 unknown_field` on unknown keys).
  - Added `ui_prefs` object to `GET /api/super` and SSE `super` snapshots (`delegate_decision` and `POST /api/super/settings` remain backward compatible).
  - Added CLI `calico prefs get [--json]` and `calico prefs set [--coat ...] [--phrase-pack ...] [--phrase-custom ...] [--phrase-custom-file ...] [--delegate-enabled ...] [--delegate-label ...] [--composer-dispatch-bar <true|false>] [--reset] [--json]`.
- **Historical Topic Organization (`GET /api/super/topics`, `POST /api/super/topics/organize`, `calico topic`) — additive, backward compatible**:
  - Added `GET /api/super/topics` returning exact topic counts and last activity timestamps across live and cold history (default limit `50`, empty name for uncategorized records, including timer-only and pin-only topics).
  - Added owner-only `POST /api/super/topics/organize` accepting `from` or explicit ID lists (`entries`, `workers`, `timers`), `to`, and optional `dry_run`, returning actual change counts (HTTP `404` if any explicit ID is missing) and bumping `chat_revision` on commit.
  - Added CLI `calico topic ls`, `calico topic mv`, and `calico topic set` with preview (`--dry-run`), repeatable comma-separated ID flags, and `--json`.
- **Optional Plugin Sidebar Metadata (`plugin.json`, `GET /api/super/plugins`, `LocalPluginUpdateDiff`) — additive, backward compatible**:
  - Plugin manifests, install previews (`LocalPluginPreviewManifest`), and `status_cmd` JSON accept an optional `sidebar` object (`enabled`, `title`, `path`, `url`, `icon`) validated against unsafe URL schemes and path traversal.
  - `GET /api/super/plugins` (`LocalPluginView`) includes resolved optional `sidebar` (`enabled`, `title`, `url`, `icon`) when a plugin exposes a valid web page entry or sets `sidebar.enabled: false`; omitted for background plugins without page entries.
  - `LocalPluginUpdateDiff` emits `sidebar_url_added`, `sidebar_url_changed` (`requires_confirmation: true`), and `sidebar_url_removed`.
- **Safe Operational CLI & Read-Only Pins / Machine-Token Access (`GET /api/super/pins`, `calico pin|dismiss|quota|engines|rename`) — additive, backward compatible**:
  - Added read-only `GET /api/super/pins` returning `{pinned, pinned_topics, pending}` with `ETag` (non-null slices), and extended read-only paired-machine token access to `GET /api/super/pins`, `GET /api/quota`, `GET /api/super/engines`, `GET /api/models`, and `GET /api/identity` (mutating routes and `GET /api/devices` remain owner-only).
  - Added CLI subcommands `calico pin`, `calico dismiss`, `calico quota` (read-only), `calico engines` (read-only), and `calico rename` (display names only).
- **Search, Memory, Show, Spawn/Send/Reply, Feishu Card 2.0 & Runtime Flags — additive / cleanup, backward compatible**:
  - `GET /api/super/search` (`scope=worker` / `scope=all`): worker hit `route` adds `status`, `ended`, `session`, `machine`, `created_at`, and optional `ended_at`.
  - `GET /api/super/memory`: adds optional `last_dream_outcome` (`ok` | `skipped` | `failed` | `recovered`), included in ETag calculation.
  - `calico show <entry>` / `GET /api/super/show/<entry>` adds `triggers:` and `workers:` backlinks when present; `calico show <worker>` adds `machine: <host>  session: <id>` to the header; delivered Router event headers include `· entry <id>`.
  - `POST /api/super/spawn` (202), `POST /api/super/send` (202), and `POST /api/super/reply` (200): removed legacy prose `"note"` and non-blocking reply-length / `--topic` date-prefix-strip soft `"warning"` fields (`POST /api/super/send` returns structured `"status": "queued"`; real `--re`/`--worker` diagnostics and hard `400` validations are unchanged). `calico reply` now rejects ambiguous unquoted flag-split positionals, `"-"` mixed with extra words, and simultaneous positional text with unread non-empty stdin.
  - Feishu Card JSON 2.0 pending cards add optional `action="delegate"` button (when eligible) and single-line `tag="input"` (`action="inline_reply"`) on pending `--opt` / `--check` cards.
  - `calico serve` / `calico node` add optional `--isolated`, `--exit-with-parent`, and `--parent-pid` flags (plus `--adopt` on `serve`, env vars `CALICO_ISOLATED`, `CALICO_ADOPT_DB`, `CALICO_EXIT_WITH_PARENT`, `CALICO_PARENT_PID`, `CALICO_HERDR_LIFECYCLE`), internal `calico _herdr-guard` subcommand, and SQLite `kv["hub_binding"]`.
  - Served `GET /share-card.js` and `GET /share-card.css` are now comment/whitespace-stripped via `BundleFS`.
- **Breaking changes**: None.

---

## v0.4.9 (2026-12-10)

### Highlights

- **Seamless Hub Cutover During Active Router Turns (`internal/calico/{hub_restart.go,hub_restart_test.go,updates.go,updates_test.go,updates_codesign_test.go,queued_update_ui_test.go,update_cli.go,super_router.go,super_delivery.go,super_loop.go,super_worker_runtime.go,super.go,super_chat_turn.go,msg_lifecycle.go,handover.go,dream.go,engine_switch.go,cli.go,cli_reconnect_test.go,db.go,store.go,server.go,main.go}`, `web/{i18n.js,js/{00-core-api-pickers.js,01-auth-state-notify.js,03-calico-header.js,11-sessions-prefs-devices.js},unread_upgrade_reload_test.go}`, `docs/demo/`)**:
  - Unified manual and automatic Hub updates behind a seamless cutover gate that stages and signs releases while continuing to serve, coordinates against active dreams and handovers, drains in-flight deliveries, and checkpoints unconfirmed Router/worker deliveries and queued engine switches in SQLite before `exec` so the new binary restores turn state ahead of new work while active Router and worker `herdr` sessions keep running uninterrupted.
  - Drained update HTTP receipts cleanly before restarting, kept staged release binaries intact when an in-flight delivery exceeds the drain window (waking the pending updater once handover or Router launch completes), added CLI reconnect retries across brief cutover windows, and updated the Web UI to promote staged automatic updates immediately, verify interrupted receipts, preserve active drafts/overlays, and offer non-disruptive refresh prompts.
- **Generic Approval Consume API, Optional `payload_sha256` Binding & Owner Authorization Hardening (`internal/calico/{approval.go,approval_consume_api_test.go,approval_security_test.go,cli.go,db.go,hub.go,local_plugin_proxy.go,main.go,pair_code_stale_contract_test.go,pair_code_stale_test.go,server.go,store.go,super.go,super_outbox.go,superapi.go,superapi_chat.go,superapi_integrations.go,superapi_messages.go,superapi_webhooks.go,superapi_workers.go}`)**:
  - Added generic single-use human approval consumption (`POST /api/super/approvals/consume` and `calico approval consume`) backed by atomic SQLite updates (`RowsAffected == 1`), `plugin:<id>:<verb>` action scopes alongside built-in external-send actions, optional 64-character lowercase hex `payload_sha256` constant-time binding (with idempotent SQLite migration and bidirectional target/payload validation), and structured `400`/`401`/`403`/`409` JSON error codes.
  - Persisted approval scopes before publishing cards, enforced owner authorization across approval picks, batch picks, Hub configuration, pairing, plugin installation/proxy, file reads, and live terminals, omitted approval tokens from bare paired-node trigger/show views while allowing nodes to consume supplied tokens, and restored full owner permissions for paired browser sessions including `node-local-ui` loopback sessions (`POST /api/node/local-session`) so existing local-UI sessions upgrade cleanly without re-pairing.
- **Thinking Phrase Packs & Custom Phrase Editor (`web/{i18n.js,css/03-responsive-views-pickers.css,js/{01-auth-state-notify.js,02-sidebar-routing.js,05-calico-search.js,11-sessions-prefs-devices.js}}`, `internal/calico/thinking_phrase_packs_test.go`, `docs/demo/`)**:
  - Added five bilingual (`zh`/`en`) built-in thinking status phrase packs (`calico` default preserving all 40 original quips, plus `minimal`, `neko`, `anime`, and `worker`) with non-repeating Fisher-Yates rotation and retrying-status precedence, alongside a `custom` multi-line mode (control-char cleanup, trimming, blank-line filtering, 48-rune / 60-line caps, XSS-safe text rendering, and automatic fallback to `calico` when empty).
  - Added a monochrome hairline picker in Appearance settings with a live ~2.5s opacity-fade preview strip, WCAG pause/resume toggle, auto-sizing custom editor with fill-examples helper, `localStorage` persistence (`calico.phrasePack` / `calico.phraseCustom`), and cross-tab sync.
- **Pet Coat Theme Inheritance in Peers Modal (`#31 by @HayesYu`) (`web/css/04-integrations-peers.css`, `internal/calico/{pet_coat_themes_test.go,v0311_peer_modal_test.go}`, `docs/demo/`)**:
  - Mapped `dialog.int-sheet[data-modal-kind="peers"]` local `--pm-*` tokens to global `:root` / `:root[data-coat=...]` theme variables across light and dark modes for all 6 official coat palettes, preserving monotonic dark-mode elevation contrast, translucent coat-tinted dividers, and high-contrast scannable QR plates.
- **Pinned Topic Prefix Self-Healing, Startup Alert Noise Elimination & Direct CLI Hub Transport (`internal/calico/{db.go,store.go,super_outbox.go,super_topics.go,superapi_messages.go,pinned_topics_test.go,notebook_v31_five_fixes_test.go,notebook_v31_pin_regressions_test.go,chat_stream.go,worker_boot_and_progress_test.go,cli.go,cli_hub_noproxy_test.go,local_ui.go,memory_io.go,node.go,update_cli.go}`, `web/{cache.js,js/{01-auth-state-notify.js,12b-agent-chat-stream.js,13-worker-timeline.js,17-thread-drawer.js,18-worker-drawer.js}}`, `docs/demo/`)**:
  - Automatically stripped legacy `t:` / `topic:` prefixes (case-insensitive) and discarded internal key-only entries (`r:`, `root:`, `task:`, `worker:`) across server persistence/API responses and frontend migration/rendering so existing pinned topics self-heal on upgrade; replaced the automatic global search overlay popup on unmatched pinned-topic clicks with closing any open search overlay and showing a restrained toast.
  - Eliminated false-positive worker startup error alerts from benign shell profile/rc warnings (`classifyStartupLog`, `streamChat`, and frontend `resolveStartupLogAlert`), clearing stale non-auth startup error cards immediately on active agent TUI work, structured metadata, readiness, or arriving transcript messages while preserving genuine launch failures, trust prompts, and auth walls.
  - Bypassed `HTTP_PROXY` / `HTTPS_PROXY` (`Proxy: nil`) on direct CLI and node-to-Hub HTTP clients (`newHubHTTPClient`) so egress proxies never intercept private-network Hub calls, while keeping proxy support intact for external release and integration APIs and formatting non-JSON HTML error pages concisely.
- **iPhone Portrait Keyboard Adaptation, 3-Second Grounding Verify Guard & Bundle Budget (`web/{i18n.js,css/{01-conversation-composer.css,08-worker-timeline-cot.css},js/{04-calico-chat.js,05-calico-search.js,14-files-lightbox.js,17-thread-drawer.js,20-input-menus-boot.js},ios_mobile_input_regression_test.go,iphone_duo_adapt_test.go,grounding_verify_confirm_test.go}`, `internal/calico/chat_render_perf_test.go`, `docs/demo/`)**:
  - Scoped the ultra-short touch landscape media query with `(orientation: landscape) and (min-width: 480px)` so iPhone portrait soft keyboards no longer trigger the single-row `.cbox` capsule jump, prevented quote/file strip right-edge overflow in compact landscape, and respected real `visualViewport.height` for small iOS form accessory bars (`24px < fh - visH <= 100px`) without disturbing iPadOS keyboard inset contracts.
  - Required a 3-second in-place double-tap confirmation (`"Confirm verify?"` / `"确认核查？"`) on grounding verify buttons across main chat and the thread drawer (auto-reverting after 3s, on `Escape`, or on clicking another message's verify button) with zero layout shift and keyboard focus preservation; raised the first-screen gzip budget test to 980 KB.

### Client / API Changes

- **Generic Approval Consume API & Optional `payload_sha256` Binding (`POST /api/super/approvals/consume`, `POST /api/super/reply`, `calico approval consume`, `calico reply`) — additive, backward compatible**:
  - Added Hub-authenticated `POST /api/super/approvals/consume` accepting `{token, action, target?, payload_sha256?}` to atomically verify and consume a single-use human approval token, returning `200 {ok: true, token, action, target, payload_sha256, consumed_at}` or structured `400`/`401`/`403`/`409` JSON errors (`not_found`, `pending`, `revoked`, `expired`, `already_used`, `action_mismatch`, `target_mismatch`, `payload_mismatch`; optional `target` and `payload_sha256` bindings are checked bidirectionally).
  - `POST /api/super/reply` (and `calico reply`) adds optional `approval_payload_sha256` (`--approval-payload-sha256 <64-hex>`), accepts `plugin:<id>:<verb>` in `approval_action` (`--approval-action`), rejects invalid approval scopes, and reports `approval_binding_failed` if scope persistence fails.
  - Added CLI subcommand `calico approval consume --token <tok> --action <act> [--target <t>] [--payload-sha256 <64-hex>]`, requiring HTTP `200` and a matching receipt and surfacing Hub error codes on failure.
- **Owner Authorization & Node-Local-UI Browser Sessions (`POST /api/node/local-session`, paired-node vs owner routes) — security refinement, backward compatible for browser UI**:
  - Browser sessions minted via `POST /api/node/local-session` (including previously persisted `node-local-ui` sessions) retain full owner permissions across approval picks, batch picks, Hub settings, pairing, plugin installation/proxy, file reads, and live terminal routes.
  - Bare machine credentials remain restricted to worker, CLI, and sync endpoints (blocked from owner routes and omitted from approval tokens in trigger/show views), while remaining authorized to consume supplied approval tokens via `POST /api/super/approvals/consume`.
- **Seamless Hub Cutover (`POST /api/update`, automatic Hub updates) — behavior update, backward compatible**:
  - Manual and automatic Hub updates share the same cutover gate and can apply during active or blocked Router turns while keeping Router and worker `herdr` sessions running and checkpointing in-flight deliveries and queued engine switches across restart.
  - `POST /api/update` flushes a complete `200` receipt before exec'ing the new binary, returning `202` when deferred by active memory work (dream/handover) or when an in-flight delivery exceeds the drain window (keeping the staged package intact).
- **Pinned Topics Prefix Normalization (`GET /api/super`, SSE `super`, `GET /api/super/notebook`, `POST /api/super/topics/pin`) — bug fix / normalization, backward compatible**:
  - Server-side `pinned_topics` loading, persistence, and API responses automatically strip legacy `t:` / `topic:` prefixes (case-insensitive), deduplicate case-insensitively, and drop or reject internal key-only entries (`r:`, `root:`, `task:`, `worker:`).
- **Breaking changes**: None.

---

## v0.4.8 (2026-12-10)

### Highlights

- **Notebook v3.1 Overhaul: 2-Tab Fusion, Persistent Topic Pinning, Layered Dates & Smooth WAAPI Motion (`internal/calico/{notebook.go,store.go,super.go,super_topics.go,superapi.go,pinned_topics_test.go,notebook_*_test.go}`, `web/{cache.js,i18n.js,index.html,css/{03-responsive-views-pickers.css,05-notebook-sidecard.css},js/{16-notebook.js,16a-notebook-pins.js,16b-notebook-morph.js,17-thread-drawer.js},subtle_dates_test.go}`, `docs/demo/`)**:
  - Consolidated the floating notebook sidecard to 2 slash tabs (`Topics / Bookmarks`, renaming message pinning to Bookmarks with monochrome dog-eared bookmark icons), natively fusing multi-task `tasks/*.md` checklists with 12px SVG progress rings and frameless icon footer actions (`Continue` / `Details` / `Task`) into matching topic rows, and locking wide-desktop width to 256px with vertical-only expansion and 1280px/1440px zero-overlap chat spacing.
  - Added cross-device persistent topic pinning (`POST /api/super/topics/pin`, case-insensitive matching, atomic SQLite persistence, out-of-window retention, and search-backed click hydration), 45s user-presence gating for idle bottom auto-read with a 30-minute formed-topic cooling buffer, and subtle layered calendar dates across cross-day notebook items, live worker elapsed badges, and day-grouped ended/archived history.
  - Replaced JS rAF morphing with compositor-native WAAPI height/clip transitions, unified staggered opacity reveals across all expanded folds, preserved floating shadows during morph, and eliminated cold-open jump and silent refresh list flashes.
- **Text-Selection Excerpt Quote Replies & Navigation Persistence (`internal/calico/{store.go,super_quotes.go,superapi_chat.go,msg_lifecycle.go,integration.go,selection_quote_test.go}`, `web/{index.html,i18n.js,css/*,js/{02-sidebar-routing.js,06-calico-asks-compose.js,14-files-lightbox.js,17-thread-drawer.js,20-input-menus-boot.js},composer_quote_preserve_test.go}`, `docs/demo/`)**:
  - Enabled highlighting any text span inside a main-chat or thread-drawer message (paragraphs, lists, tables, code blocks) to quote that exact excerpt (`quote_text`, up to 300 runes) via a desktop floating capsule or touch above-composer strip, preserving automatic topic inheritance, `--opt`/`--check` settlement, and excerpt framing in Router triggers.
  - Preserved active composer quote and excerpt reply targets cleanly across view navigation and live SSE updates.
- **5-Second Delete Undo Window & Customizable Delegate Decision Button (`internal/calico/{chat_delete.go,store.go,super.go,super_loop.go,super_delivery.go,super_router.go,superapi.go,superapi_settings.go,approval.go,chat_undo_delegate_pref_test.go}`, `web/{index.html,cache.js,i18n.js,css/{01-conversation-composer.css,03-responsive-views-pickers.css},js/{01-auth-state-notify.js,02-sidebar-routing.js,04-calico-chat.js,04b-calico-chat-receipts.js,04d-calico-chat-paging.js,06-super-render.js,06a-pending-queue.js,10-inbox-timers-settings.js,11-sessions-prefs-devices.js,14-files-lightbox.js}}`, `docs/demo/`)**:
  - Added a 5-second monochrome undo bar (`#chat-undo-bar`) on main-chat deletion backed by short-lived (12s TTL) server delivery holds (`scope: "hold" | "release"`) so queued unsent messages cannot be delivered during the undo window, restoring order/quotes/fold states intact on undo and flushing safely on consecutive deletes or `pagehide`.
  - Added cross-device Settings (`delegate_decision_enabled`, `delegate_decision_label`, 1–24 runes) to toggle or customize the decision-bar delegate button copy with live updates, automatic deduplication, and external approval-token protection.
- **Foldable Multi-Form Adaptation & Velocity-Matched Mobile Drawer Physics (`web/{css/*,js/{01-auth-state-notify.js,02-sidebar-routing.js,03-calico-header.js,11-sessions-prefs-devices.js,15-drawer-shell-sidebar-dock.js,20-input-menus-boot.js},iphone_duo_adapt_test.go,mobile_drawer_dismiss_feel_test.go}`, `docs/demo/`)**:
  - Adapted layouts, safe-area insets, ≥44px touch targets, and viewport/popover state machines across foldable, short-landscape, compact split-view, and medium-portrait viewports using orthogonal width × height × pointer media queries and pointer-aware auto-focus gating.
  - Matched mobile bottom-sheet and tablet/foldable horizontal drawer dismiss transitions to real release velocity and crisp exit curves with zero layout reads during drag and full `prefers-reduced-motion` compliance.
- **External Cursor CLI & IDE Session Discovery, Viewing & Takeover (`#30 by @patric-lynn`) (`internal/calico/{cursor_external.go,cursor_external_test.go,chat.go,chat_parsers.go,desktop.go,external.go,server.go,tcc_guard.go}`, `web/js/11-sessions-prefs-devices.js`, `docs/demo/`)**:
  - Discovers live `cursor-agent` CLI processes and resting sessions under `~/.cursor/chats/<md5(cwd)>/<id>/store.db` and `~/.cursor/acp-sessions/<id>/store.db` (selecting the fresher store including active `-wal` writes), adding a read-only SQLite + protobuf transcript reader (`cursor-store`) with snapshot, live SSE updates, earlier-page pagination, and non-destructive CLI takeover (`calico _bridge cursor --resume <id>`) via checkpointed copies into `acp-sessions/<id>/`.
  - Discovers recent Cursor IDE sessions under `~/.cursor/projects/<slug>/agent-transcripts/` (`cursor-transcript`) with optional read-only `state.vscdb` enrichment under `tccPermGuard` (read-only with HTTP `409` on takeover), and deduplicates ended Cursor CLI sessions between external and history views in Web UI.
- **First-Class Pi & Oh My Pi Router Engines (`internal/calico/{engine_switch.go,router_fallback.go,models.go,onboarding.go,pi_rpc_bridge.go,context.go,cli_auth.go,worker_error.go,engine_switch_test.go,engine_switch_contract_test.go,omp_bridge_test.go,pi_rpc_bridge_test.go,handover_api_test.go,context_test.go,cli_auth_test.go}`, `web/js/{03-calico-header.js,06-calico-onboarding.js,10-inbox-timers-settings.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Promoted `pi` ("Pi") and `omp` ("Oh My Pi", normalizing `"oh-my-pi"` alias) to first-class Router engines across settings, top-bar switching, fallback, onboarding, and CLI auth-wall recognition, adding Pi RPC `type:"usage"` transcript emission and short camelCase/snake_case usage parsing in `context.go` for live context tracking and automatic handover.
- **Atomic Peer Inbound Receipt Commit, Opt-In Unattended Allowlists & Plugin Config Precision (`internal/calico/{peer.go,peer_ingest.go,peer_pull.go,peer_ingest_test.go,approval.go,feishu_inbound.go,feishu_ws.go,superapi_integrations.go,unattended_allowlist_test.go,local_plugins.go,local_plugins_ops.go,local_plugins_test.go}`, `web/{js/07-automation-integrations.js,css/04-integrations-peers.css,plugin_string_list_trailing_space_test.go}`)**:
  - Unified peer inbound deduplication, correspondence, linked trigger, timeline entry, and thread writes into a single `BEGIN IMMEDIATE` SQLite transaction (with 4s writer deadline, replay repair for incomplete legacy receipts, and HTTP `409 Conflict` poison-pill handling on deterministic `msg_id`/thread conflicts).
  - Added opt-in Hub startup environment allowlists (`CALICO_AUTO_APPROVE_FEISHU_CHATS`, `CALICO_AUTO_APPROVE_PEERS`, empty by default) for unattended external sends, and added `preserve_trailing_space` support on plugin `string_list` schema fields.
- **Cold-Start Slimming, Batch-1 SQLite Governance & Full-Site Polish / Reliability (`internal/calico/{db.go,db_maintenance.go,memapi.go,notebook.go,superapi.go,super_grounding.go,cli_auth.go,updates.go,updates_codesign.go,perf_p0p2_backend_test.go,ux_polish_1209_test.go}`, `web/{bundle.go,index.html,share-card.{js,css},css/*,js/*,perf_p1p2_frontend_test.go,share_card_test.go}`, `docs/install.sh`, `docs/demo/`)**:
  - Slimmed default `/api/super` & SSE snapshots (capping 12h ended workers at 15 with compact `ended_worker_index` and on-demand `/api/super/worker/{name}` hydration), switched `GET /api/super/memory` to summary-first mode with ETag/304 on memory files and `/api/super/notebook`, extended `BundleFS` stripping to `i18n.js`/`quota.js`/`cache.js`/`quota.css`, eliminated desktop/mobile cold-start reflow & CLS, deduplicated `/api/super/peers` boot calls, paused hidden-tab `/api/devices` polling, and lazy-loaded `share-card.js`/`.css` (~50.5 KiB gzip saved on first screen).
  - Added non-blocking SQLite maintenance (`journal_size_limit=16 MiB`, `auto_vacuum=INCREMENTAL`, nightly/low-peak batched pruning of stale terminal triggers, expired approval tokens, and completed one-shot disabled timers while preserving paused recurring timers, plus FTS5 optimize/escaping and WAL truncate).
  - Fixed metrics card cross-column overflow on Canvas and DOM, Share Card short user bubble sizing/asymmetric corners/baseline, mobile `.msg-acts` tap shift, xterm 4.5:1 light/dark ANSI contrast, auth-wall false positives on multi-line replies/fenced code blocks/cold starts, historical `--re` grounding guards, and macOS `codesign` preservation plus narrowed `$HOME/.calico` launchd `WorkingDirectory` across upgrades.

### Client / API Changes

- **Persistent Topic Pinning (`POST /api/super/topics/pin`, `GET /api/super`, SSE `super`, `GET /api/super/notebook`) — additive, backward compatible**:
  - Added authenticated `POST /api/super/topics/pin` accepting `{"topic": string, "pinned"?: bool}` (omitting `pinned` toggles; matching/dedup/removal is case-insensitive on trimmed values, capped at 50 entries) and returning `200 {"ok": true, "topic": string, "pinned": bool, "pinned_topics": string[]}` (`400` on invalid JSON or blank topic; `500` on SQLite persistence failure without mutating in-memory state or broadcasting SSE).
  - `GET /api/super`, SSE `super`, and `GET /api/super/notebook` add non-null `pinned_topics` (`[]string`), and pinned historical topics are preserved across history window pruning and the 30-item summary cap.
- **Text-Selection Excerpt Quote Replies (`POST /api/super/say`, `GET /api/super`, SSE `super`, `GET /api/super/earlier`) — additive, backward compatible**:
  - `POST /api/super/say` adds optional `quote_text` (`string`, normalized and capped at 300 runes) to attach a selected excerpt when `re`/`reply_to` resolves to a valid chat entry.
  - `Quote` (`Entry.re`) adds optional `excerpt` (`bool`, `omitempty`, defaults to `false` on legacy entries).
- **Delete Undo Delivery Holds (`POST /api/chat/delete`) — additive, backward compatible**:
  - `POST /api/chat/delete` adds `scope` values `"hold"` and `"release"` for short-lived (12s TTL) delivery holds during the 5-second undo window, and adds optional `queued_ids` (`[]string`, `omitempty`) to `scope: "preview"` and `"hold"` responses.
- **Customizable Delegate Decision Button (`GET/POST /api/super/settings`, `GET /api/super`, SSE `super`) — additive, backward compatible**:
  - `Settings` and top-level partial patches on `POST /api/super/settings` add optional `delegate_decision_enabled` (`*bool`, default `true`) and `delegate_decision_label` (`*string`, sanitized single-line 0–24 runes; returns `400 delegate_decision_label_invalid` when >24 runes).
  - `GET /api/super` and SSE `super` snapshots add optional `delegate_decision` (`{enabled: bool, label?: string}`, `omitempty`).
- **External Cursor CLI & IDE Sessions (`GET /api/external`, `GET /api/external/{id}`, `POST /api/external/{id}/takeover`) — additive, backward compatible**:
  - External session discovery, preview, live SSE updates, pagination, and takeover APIs now include Cursor CLI (`cursor-store`, resumable via `calico _bridge cursor --resume <id>`) and Cursor IDE (`cursor-transcript`, read-only with `can_take_over: false` and HTTP `409 Conflict` on takeover).
- **First-Class Pi & Oh My Pi Router Engines (`GET /api/super/engines`, `GET /api/super/onboarding`, `POST /api/super/router/engine`, `POST /api/super/settings`) — additive, backward compatible**:
  - Agent `kind` values `"pi"` and `"omp"` (with `"oh-my-pi"` normalized to `"omp"`) are now first-class Router engines across `engines[]` (`router: true` when installed), `POST /api/super/router/engine` (`kind`), and `POST /api/super/settings` (`router_kind`, `router_fallback_kind`; `"auto"` effort dropped for `pi`, preserved for `omp`).
  - `calico _bridge pi` JSONL transcripts now emit `type:"usage"` records (`used`, `window`, `input_tokens`, `output_tokens`) consumed by Router context tracking and auto-handover.
- **Slimmed `/api/super` Workers, Summary-First `/api/super/memory` & ETag Caching (`GET /api/super`, SSE `super`, `GET /api/super/memory`, `GET /api/super/memory/file`, `GET /api/super/notebook`) — behavior update, backward compatible**:
  - `GET /api/super` and SSE `super` default to all active workers plus at most 15 most recently active ended workers within 12h; adds optional `?workers=all` for uncapped worker lists, optional `ended_workers_total` (`int`), `ended_workers_omitted` (`int`), and `ended_worker_index` (`[]EndedWorkerIndexEntry`) snapshot fields, and optional `task_clipped` / `note_clipped` (`bool`, `omitempty`) on slimmed ended `Worker` views (`GET /api/super/worker/{name}` remains lossless with `*_clipped` cleared).
  - `GET /api/super/memory` now defaults to slim summary mode (`summary_mode: true`, omitting `tasks/done/` with `done_count`); adds `?full=1` (legacy full-body payload), `?meta=1` (`meta_mode: true`, pure metadata with zero inline bodies), and `?file=<path>` returning `{"file": ...}` with `ETag` + `304 Not Modified` (also added on `GET /api/super/memory/file`).
  - `GET /api/super/notebook` adds `ETag` and `Cache-Control: no-cache` headers and returns `304 Not Modified` on matching `If-None-Match`.
- **Peer Inbox Conflict Status, Plugin Schema Option & Opt-In Hub Env Allowlists (`POST /api/peer/inbox`, plugin `config_schema`, Hub env) — additive / refinement, backward compatible**:
  - `POST /api/peer/inbox` returns HTTP `409 Conflict` (instead of `500`) on deterministic `msg_id`/thread conflicts; peer pull skips and ACKs `409` responses as poison pills.
  - Plugin `config_schema` `string_list` fields add optional `preserve_trailing_space` (`bool`, `omitempty`, default `false`).
  - Hub startup supports optional opt-in environment allowlists `CALICO_AUTO_APPROVE_FEISHU_CHATS` and `CALICO_AUTO_APPROVE_PEERS` (empty by default).
- **Breaking changes**: None (clients relying on legacy full-body `/api/super/memory` or uncapped ended workers in `/api/super` can pass `?full=1` or `?workers=all`).

---

## v0.4.7 (2026-12-09)

### Highlights

- **Omit Zero `waiting_timer_next_run` & Guard Zero Timestamps (`#29 by @LuckyCM`) (`internal/calico/{super_topics.go,timer_waiting_topic_test.go}`, `web/{cache.js,js/17-thread-drawer.js,waiting_timer_thread_drawer_test.go}`, `docs/demo/`)**:
  - Changed `SuperTopicView.WaitingTimerNextRun` from value `time.Time` to `*time.Time` (`omitempty`) populated only when non-zero, fixing the `v0.4.6` regression where topics without active waiting timers serialized `"0001-01-01T00:00:00Z"` and displayed spurious waiting badges (`1/1 08:05` in UTC+8) in the sidebar/topic drawer.
  - Added defensive `validWaitingTimerTime` guards in `web/cache.js` and `web/js/17-thread-drawer.js` so zero or invalid timestamps from cached snapshots are stripped and never rendered.
- **Keep Prior Tool Output Out of Confirmation Dialog Cards (`internal/calico/{chat_approval.go,approval_dialog_leak_test.go}`, `web/js/13-worker-timeline.js`, `docs/demo/`)**:
  - Recorded all horizontal rules (including titled rules) in `parseApproval` so rules inside or below options never overwrite the upper dialog boundary, with tab-bar and prior tool-output fallbacks when no upper rule exists.
  - Mirrored tab-bar and prior tool-output truncation in `readDialog` before computing base indentation and headline while keeping legitimate dialog prose intact.
- **Hub-Observed Grounding Hints & Minimal Click-to-Verify Warnings (`internal/calico/{store.go,super.go,super_grounding.go,super_grounding_test.go,super_outbox.go,super_router.go,superapi_chat.go}`, `web/{i18n.js,css/{01-conversation-composer.css,06-rich-rendering-motion.css},js/{04-calico-chat.js,04c-calico-chat-threads.js,05-calico-search.js,06-calico-asks-compose.js,06-super-render.js,14-files-lightbox.js,17-thread-drawer.js}}`, `docs/demo/`)**:
  - Added objective Hub-observed provenance tracking (`Entry.grounding`) for Calico replies via a bounded 150ms turn transcript/tool scan with one-shot router-settle backfill when `mode == "unknown"`, paired with anti-false-positive gating (exempting user attachment/image triggers, pure opinions/acknowledgments, multi-worker batch sibling topic differences, and pure worker turns with rewritten `--topic` while keeping strict isolation on mixed human+worker turns).
  - Kept `checked`, `from_task`, and `unknown` replies silent in main chat and thread drawer, rendering only abnormal `memory` and `no_check` warnings as restrained warm-amber click-to-verify prompts (at `.msg-acts` left edge on regular replies and `.grounding-meta` above decision buttons/receipts on decision cards) that send a quoted live-verification request via `POST /api/super/say` preserving `reply_to` and `topic`.

### Client / API Changes

- **Topic Waiting-Timer Timestamp Omission (`GET /api/super`, SSE `super`) — bug fix, backward compatible**:
  - `SuperTopicView.waiting_timer_next_run` changed from value `time.Time` to `*time.Time` (`omitempty`) and is omitted whenever no active waiting timer exists or its `next_run` is zero (preventing `"0001-01-01T00:00:00Z"` emission from `v0.4.6`).
- **Hub-Observed Reply Grounding (`GET /api/super`, SSE `super`, `GET /api/super/earlier`) — additive, backward compatible**:
  - `Entry` adds optional `grounding` (`*EntryGrounding`, `omitempty`): `{mode, label?, worker?, evidence?}`, where `mode` is `"checked" | "from_task" | "memory" | "no_check" | "unknown"` and `evidence` holds up to 5 sanitized `GroundingEvidence` items (`{kind, summary, worker?}`). Omitted on historical or exempt entries; `mode == "unknown"` may be backfilled once when the Router turn settles.
- **Explicit Topic Preservation on User Say (`POST /api/super/say`) — additive, backward compatible**:
  - `POST /api/super/say` adds optional `topic` (`string`, normalized via topic validation rules) to preserve an explicit topic on the created user `Entry` and its ingested trigger.
- **Breaking changes**: None.

---

## v0.4.6 (2026-12-09)

### Highlights

- **Cross-Engine Reasoning Effort Preview & Queued Busy Engine Switch (`internal/calico/{engine_switch.go,models.go,handover.go,super.go,super_loop.go,superapi.go,superapi_settings.go,engine_switch_test.go,engine_switch_contract_test.go,topbar_effort_picker_test.go}`, `web/{i18n.js,css/07-header-onboarding-sidebar.css,js/03-calico-header.js}`, `docs/demo/`)**:
  - Surfaced and applied reasoning effort chips directly in the top-bar cross-engine switch preview, supporting explicit `"default"` resets (`effort_explicit`) and automatic step-down alignment (`alignEffortToChoices`) when the target engine or standalone plugin supports a narrower effort set.
  - Changed busy-router cross-engine switching (`force: false`) from failing with `409 router_busy` to queuing a last-write-wins pending switch (`202 Accepted`, `router.pending_switch`) that automatically hands over (or restarts) on the first safe idle/down window, with cancellation via `POST /api/super/router/engine/cancel` (or switching back to the running engine) while preserving `force: true` immediate escape and strict `handover_in_progress` / `hub_updating` guards.
- **Delete Main-Chat Message or Confirmed Linked Turn (`#25 by @yingxu95827`) (`internal/calico/{chat_delete.go,chat_delete_test.go,db.go,search_index.go,store.go,super.go,super_quotes.go,superapi.go}`, `web/{cache.js,i18n.js,css/01-conversation-composer.css,js/{01-auth-state-notify.js,04d-calico-chat-paging.js,14-files-lightbox.js,17-thread-drawer.js,20-input-menus-boot.js}}`, `docs/demo/`)**:
  - Added single-message deletion and preview-then-commit linked-turn deletion for `chat:main` (`POST /api/chat/delete`) following explicit reply and worker-origin edges without conflating interleaved work, with transactional SQLite + FTS5 cleanup, `chat_revision` / `deleted_entries` reconciliation across restored hubs and clients, `Entry.turn_origin` tracking for unquoted replies, and mobile-fitted action controls.
- **Quota Usage Pace Indicator Against Reset Window (`#20 by @Darcy413`) (`internal/calico/{quota.go,quota_pacing_test.go}`, `web/{quota.js,quota.css,i18n.js,quota_pacing_test.go}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Populated `QuotaWindow.duration_mins` across Codex, Claude, and Agy quota snapshots (`parseAgyUsageOutput` / `parseAgyUsageTSV`) and rendered a quiet expected-remaining pacing tick mark on active, non-exhausted progress bars, placing exact pace delta (±2% on-pace band), expected remaining percentage, and daily allowance estimates in tooltips and `aria-valuetext`.
- **Share Card Studio Parity: 3-Level Pairing, Rich Tables, Details, Static SVG & Crisp QR Footer (`web/{share-card.js,share-card.css,i18n.js,share_card_test.go}`, `docs/demo/`)**:
  - Upgraded pure-Canvas share card rendering with 3-level question pairing, nested inline Markdown, CJK word/kinsoku line-wrap alignment, rich table pills, collapsible `<details>` layout, static SVG rendering, and crisp DOM/PNG QR footer parity across coat and light/dark themes.
- **Parallel-Worker Reply Provenance & Topic Header Restoration (`#24 by @LuckyCM`) (`internal/calico/{cli.go,super.go,super_quotes.go,superapi_chat.go,reply_provenance_test.go,router_topic_test.go,source_badge_test.go}`, `web/js/06-super-render.js`, `docs/demo/`)**:
  - Abolished synthetic previous-message quote fabrication (`prevInTh`) to prevent cross-talk quotes among parallel same-topic workers, attributing replies strictly by priority: explicit `--re` > explicit `--worker` or unambiguous single-worker active turn (`Worker.OriginEntry` first, then worker-label `Quote`) > pure topic.
  - Restored topic headers across cross-topic hidden worker reports and single-message named topic switches (`#24`).
- **Active One-Shot Waiting Timer Topic Retention (`#27 by @LuckyCM`) (`internal/calico/{cli.go,store.go,super.go,super_loop.go,super_topics.go,superapi.go,superapi_timers.go,timer_waiting_topic_test.go}`, `web/{cache.js,i18n.js,css/03-responsive-views-pickers.css,js/17-thread-drawer.js,waiting_timer_thread_drawer_test.go}`, `README.md`, `README.zh-CN.md`, `docs/demo/`)**:
  - Added optional `topic` on timers (`calico timer add --topic`, auto-inheriting unambiguous active Router turn topics and propagating them onto fired triggers and replies) and kept main-chat topics with active one-shot (`in` / `at`) waiting timers in the active topics list with a quiet waiting indicator.
- **Session Scan Pruning, Lock-Free Claimed I/O, Decoupled Delivery Timeouts & macOS 16 GiB Memory Guard (`internal/calico/{codex_guess.go,claude_guess.go,agy.go,chat_approval.go,external.go,quota.go,session_guard.go,super.go,super_delivery.go,super_loop.go,super_router.go,super_worker_runtime.go,worker_content_block.go,worker_liveness.go,mem_guard.go,session_scan_perf_test.go,mem_guard_test.go,chat_render_perf_test.go}`)**:
  - Replaced full-directory walks with reverse-date Codex rollout scanning (`walkCodexRolloutsRecent`, `YYYY/MM/DD` pruning `< modFloor - 24h`) + O(1)-verified session ID caches (`findCodexRolloutByID`, `findClaudeSessionByID`), mtime-sorted Claude scanning with a 150ms fallback budget, Agy `modFloor` pruning, and early-stopping quota scans.
  - Moved all disk I/O and symlink normalization out of `claimed.Lock()` via short-lock snapshots and atomic candidate commits, and decoupled pre-delivery transcript baseline capture (750ms bounded timeout with in-flight deduplication) from `herdr.Prompt` (independent 10s budget).
  - Eliminated macOS 16 GiB false memory warnings by counting `vm_stat` `Pages purgeable` (clamped to physical RAM), tuning `<=16 GiB` desktop Warning floors (10% / 1.5 GiB enter, ~13% exit, 1 GiB Critical), suppressing Warning chat/Router spam when emergency hibernation selects 0 workers, and gating sustained Warnings with a 2h cooldown while keeping Critical alerts and spawn circuit-breaking intact.

### Client / API Changes

- **Main Chat Message & Turn Deletion (`POST /api/chat/delete`, `GET /api/super`, SSE `super`) — additive, backward compatible**:
  - Added `POST /api/chat/delete` accepting `{id, scope: "preview" | "message" | "turn", ids?: string[]}` and returning `200 {items?: [{id, role, text}], ids: string[], revision: int}` (`400` invalid id/scope, `404` message not found in `chat:main`, `409` turn changed since preview).
  - `superView` adds optional `chat_revision` (`int`, `omitempty`) and ephemeral `deleted_entries` (`[]string`, `omitempty`, 1m TTL); `Entry` adds optional `turn_origin` (`string`, `omitempty`).
- **Cross-Engine Reasoning Effort & Queued Busy Switch (`POST /api/super/router/engine`, `POST /api/super/router/engine/cancel`, `GET /api/super`, SSE `super`) — additive, backward compatible**:
  - `POST /api/super/router/engine` adds optional `effort_explicit` (`bool`, allows explicitly resetting effort to `"default"`/empty instead of inheriting previous effort) and `cancel` (`bool`, cancels a queued switch).
  - When the Router is busy and `force` is omitted/false, `POST /api/super/router/engine` queues a last-write-wins switch and returns `202 Accepted {ok: true, queued: true, switched: false, mode: "queued", kind, current, pending_switch, settings}` (targeting the already-running engine cancels any queue and returns `200 {ok: true, switched: false, queued: false, canceled, mode: "canceled", ...}`). `force: true` still forces an immediate restart; `handover_in_progress` and `hub_updating` remain enforced.
  - Added `POST /api/super/router/engine/cancel` returning `200 {ok: true, canceled, queued: false, current, settings}`.
  - `routerView` adds optional `pending_switch` (`*PendingEngineSwitchView`: `{kind, label?, model?, effort?, effort_explicit?, queued_at?}`).
- **Reply Worker Provenance (`POST /api/super/reply`, `calico reply`) — additive, backward compatible**:
  - `POST /api/super/reply` adds optional `worker` (`string`, used when `re` is omitted); `calico reply` adds optional `--worker <name>`.
- **Timer Topic & Waiting-Timer Topic Fields (`POST /api/super/timers`, `GET /api/super`, SSE `super`, `calico timer add`) — additive, backward compatible**:
  - `POST /api/super/timers` and `Timer` add optional `topic` (`string`, `omitempty`, normalized via topic validation rules and auto-inherited from an unambiguous active Router turn when omitted by Router); `calico timer add` adds optional `--topic "<title>"`.
  - `superView` adds optional `waiting_timers` (`[]WaitingTimerView`: `{topic, next_run}`); `SuperTopicView` adds optional `has_waiting_timer` (`bool`, `omitempty`) and `waiting_timer_next_run` (`time.Time`, `omitempty`).
- **Quota Window Duration (`GET /api/quota`, `POST /api/quota/refresh`, SSE `quota`) — additive, backward compatible**:
  - `QuotaWindow` adds optional `duration_mins` (`int`, `omitempty`) populated across Codex, Claude, and Agy snapshots for reset-window pace rendering.
- **Breaking changes**: None.

---

## v0.4.5 (2026-12-08)

### Highlights

- **Monochrome Hand-Drawn Light Reactions & Zero-Overlap Layout (`internal/calico/{reactions.go,reactions_test.go,cli.go,store.go,db.go,superapi.go,superapi_messages.go}`, `web/{cache.js,i18n.js,css/{01-conversation-composer.css,03-responsive-views-pickers.css,06-rich-rendering-motion.css},js/{04b-calico-chat-receipts.js,04c-calico-chat-threads.js,06-super-render.js,17-thread-drawer.js},left_paw_cross_floor_jump_test.go}`, `docs/demo/`)**:
  - Added 3 orthogonal monochrome hand-drawn light reactions (`ack`, `watching`, `approved`) unified with the silent-ack paw across backend (`POST /api/super/react`, `POST /api/chat/react`, `calico react`), SQLite persistence (transparently degrading legacy `noted` records onto `ack` on read/render), and Web UI.
  - Sharpened 14px SVG optics with semantic stamp colors (`--ok-muted` for `approved`, `--accent` for `watching`/`ack`), separated bubble hover actions from trailing reaction stamps with a 1px hairline divider, rendered reaction stamps alongside collapsed `Picked` (`reply-receipt`) and `Replied` (`inplace-receipt`) capsules, positioned `.mine-ack-pop` inline on the same row with an opaque light-paper / dark-graphite surface and click-through dismissal, and grouped cross-floor reply jumps (`a.mine-reply-jump`) with reaction stamps in a single right-aligned flex row (`.mine-reply-row`) for zero overlap.
- **Lightweight `calico search` CLI & History Lookup Guidance (`internal/calico/{cli.go,cli_search_test.go,super_router.go}`, `README.md`, `README.zh-CN.md`)**:
  - Added `calico search <query>` backed by the unified FTS5 index (`GET /api/super/search`) across chat entries, workers, topics, memory notes/dreams, and workspace files, supporting `--scope`, `--limit`, `--thread`, `--cursor`, and `--json` with compact single-line output, updated top-level `--help` and README references, and concise `ROUTER.md` history-lookup guidance with a live-repo fact boundary.
- **Multi-Turn Continuity, Quality-First Session Rotation & Context Limit Relaxation (`internal/calico/{handover.go,memory.go,super_router.go,super_delivery.go,super_outbox.go,super_quotes.go,router_fallback.go,superapi_settings.go,superapi_chat.go,superapi_workers.go,store.go,models.go}`, `web/{i18n.js,js/10-inbox-timers-settings.js}`, `tools/router-ablation/`, `docs/demo/`)**:
  - Restored multi-turn continuity by recording the last 10 bidirectional Human+Calico turns (550-rune multi-line preservation with SQLite fallback) in `memory/messages.md`, protecting active human windows (30m) and unresolved approval / `--opt` cards from silent rotation, and injecting a deterministic `<=3 KB` bidirectional conversation snapshot into `sessionStart()` on unflushed rotation.
  - Adopted a quality-first rotation policy across all engines: raised lightweight idle rotation floors to `>= 3h` idle and `>= 150K` tokens (clamping short/medium cache TTLs up to 3h while honoring explicit `>3h` TTLs), raised default `Settings.rotate_pct` from `60%` to `75%` when unset (`0`, preserving explicit overrides), and raised the `routerRotateMaxTokens` cap from `150K` to `250K` (`min(RotatePct%, 250K, autoCompactWindow)`).
  - Removed divergent engine-layer router hard-locks (cleaning up stale legacy guard files while preserving server-side `--confirm` approval tokens), refined `ROUTER.md` with 6 product collaboration ablation cases (`C21`–`C26`), raised inline spill limits to `2800` runes for human chat and substantive worker reports (keeping webhooks/timers/candidates at `700`), relaxed reply-to quote clipping to `800` true runes (`500` for silent option picks), added SQLite fallback and chat entry ID (`e<id>`) lookup to `Show()`, and preserved compatible `RouterEffort` across fallback, quota recovery, manual engine switch, and settings evaluation.
- **Force Router Engine Switch While Busy (`internal/calico/{engine_switch.go,engine_switch_test.go,engine_switch_contract_test.go}`, `web/{i18n.js,js/03-calico-header.js}`, `docs/demo/`)**:
  - Added optional `force: true` on `POST /api/super/router/engine` so users can escape a busy or stuck primary router (`409 router_busy`) via direct `RestartRouter` (`mode: "restart"`), skipping memory handover while persisting the newly chosen engine and keeping `confirm_required`, `handover_in_progress`, and `hub_updating` strictly enforced.
  - Progressively upgraded the inline engine-switch confirmation card in the header popover on `409 router_busy` with a direct-restart note and `"Force switch now"` action without changing the normal-state popover.
- **Neutral Unread Cue for Completed Notebook Topics (`web/{i18n.js,css/03-responsive-views-pickers.css,js/17-thread-drawer.js}`, `internal/calico/topic_unread_dot_test.go`, `docs/demo/`)**:
  - Rendered a calm, frameless neutral `.th-pop-cue.is-unread` text label ("Unread" / "未读") in the existing right-hand slot of completed unread notebook topics while preserving the two-section layout, 5-tier ordering, zero row-height growth, and dot-only indicators for in-progress topics.
- **Topics Snapshot Caching, Frontend Dead-Code Cleanup, Quota Attribution & `--check` Prompt Tightening (`internal/calico/{super_topics.go,super_topics_cache_test.go,super_outbox.go,superapi.go,quota_pool_match.go,worker_error.go,super_router.go,router_quota_fallback_test.go}`, `web/{js/*,css/*,quota.css}`, `docs/demo/`)**:
  - Cached immutable `[]SuperTopicView` snapshots on `Super` with a verifiable input fingerprint and exact 24h recency bounds (`[validAfter, validUntil]`) while reusing `pendingWithIndexLocked` entry lookup maps across `pinnedWithIndexLocked` and `superTopicsWithIndexLocked`, cutting `BenchmarkSuperStateWithLive` `ViewOnly` latency by ~81.7% and allocations by ~87.9%.
  - Removed 30 zero-reference JS declarations and dead CSS rules across `web/js/*.js`, `web/css/*.css`, and `web/quota.css` (trimming ~2.8 KB gzip from the first-screen bundle).
  - Hardened quota exhaustion detection (`quota_pool_match.go`, `routerScreenError`, `isAgentErrLine`, `hardQuotaLineMatches`) with clause-level model+exhaustion attribution, post-reply screen anchoring, and English negation/remaining-capacity vetoes to eliminate false positives, tightened `ROUTER.md` `--check` criteria to genuine off-chat wrap-ups, and isolated package-global `history` in worker-error test helpers.

### Client / API Changes

- **Lightweight Monochrome Reactions (`POST /api/super/react`, `POST /api/chat/react`, `GET /api/super`, SSE `super`, `GET /api/super/earlier`, `calico react`) — additive, backward compatible**:
  - Added `POST /api/super/react` and alias `POST /api/chat/react` accepting `{entry_id | id | re, kind, note?, by?, toggle?, off? | remove?}` where `kind` is `"ack" | "watching" | "approved"` (plus aliases such as `paw`, `ok`, `eyes`, `lgtm`), `by` is `"calico"` (default) or `"you"`, and optional `note` is capped at 80 runes; returns `200 {ok: true, entry_id, reactions, silent_ack, changed}` (`400` on invalid kind/actor/target, `404` if missing, `409` if `by="calico"` while dreaming). Legacy stored/cached `"noted"` records degrade transparently to `"ack"` on read and render.
  - `Entry` adds optional `reactions` (`[]EntryReaction`: `{kind, by?, note?, at?}`), unified with `silent_ack`.
  - CLI adds `calico react [--re ID] <ack|watching|approved> [note] [--note "..."] [--by calico|you] [--toggle] [--off]`.
- **Force Router Engine Switch While Busy (`POST /api/super/router/engine`) — additive, backward compatible**:
  - `POST /api/super/router/engine` accepts optional boolean `force` (`force: true` bypasses `409 router_busy` and switches directly via `mode: "restart"`, skipping memory handover while persisting the selected engine and still enforcing `confirm_required`, `handover_in_progress`, and `hub_updating`).
- **Chat Entry Inspection & SQLite Fallback (`GET /api/super/show/{id}`, `calico show`) — additive, backward compatible**:
  - `GET /api/super/show/{id}` and `calico show` now also accept chat entry IDs (`e<id>`, optional `#` prefix) and fall back to SQLite for trimmed triggers (`t<id>`) and entries; trigger output includes optional `entry: <entry_id>`.
- **Lightweight Search CLI (`calico search`) — additive, backward compatible**:
  - Added `calico search <query> [--scope all|chat|worker|topic|memory|file] [--limit N] [--thread ID] [--cursor C] [--json]` backed by `GET /api/super/search` (defaults `--scope` to `chat` when `--thread` is specified).
- **Quality-First Default Auto-Rotation Threshold (`GET/POST /api/super/settings`) — behavior update, backward compatible**:
  - Unset `Settings.rotate_pct` (`0`) now defaults to `75%` (previously `60%`) with a `250K` token ceiling (previously `150K`); explicit `rotate_pct` values (including `-1`) are preserved unchanged.
- **Breaking changes**: None.

---

## v0.4.4 (2026-12-07)

### Highlights

- **ACP v1.4 Session Resume, Config Options & Graceful Shutdown (`#19 by @yingxu95827`) (`internal/calico/{acp_bridge.go,acp_bridge_test.go}`, `docs/agent-plugins.md`)**:
  - Added provider-agnostic ACP v1.4 support: `session/resume` / `session/load` negotiation with method-not-found fallback, `session/set_config_option` (falling back to `session/config/set`) across flat and grouped `configOptions`, opaque model value resolution, and optional reasoning effort via `acpEffortSetter`.
  - Normalized working directories via `filepath.Abs`, enriched `session/request_permission` prompts with cached tool-call metadata, replied `cancelled` during shutdown, sent `session/close` when advertised, flushed stdin EOF before signal escalation, and drained pending RPC state cleanly.
- **Queued Idle-Cutover Updates, Silent Auto-Update & Devices Card Overhaul (`internal/calico/{updates.go,super.go,super_loop.go,superapi.go,cli.go,store.go}`, `web/{i18n.js,css/*,js/{01-auth-state-notify.js,03-calico-header.js,11-sessions-prefs-devices.js}}`, `docs/demo/`)**:
  - Added graceful queued Hub self-updates (`202 Accepted`) with background pre-download and SHA-256 verification when the Hub is busy with a Router turn, Dream, or Handover, waking cutover immediately on idle, plus `POST /api/update/cancel` and draining guards (`reason: "updating"`).
  - Added opt-out (default-on) silent `Settings.auto_update` for stable same-major semver releases (idle-only cutover, per-version backoff, zero chat noise), non-blocking automatic release checks on the Devices view (`GET /api/version?refresh=1[&force=1]`) with clickable inline status, and calmer Computers / Other Hubs cards (`+N` engine-row folding, hidden default `~`, collapsed inline add-hub form).
- **Pure-Canvas Share Card Studio, 6 Official Pet Coat Themes, Reading Font Presets & Mobile/UI Polish (`web/{share-card.js,share-card.css,index.html,i18n.js,css/*,js/*}`, `internal/calico/{pet_coat_themes_test.go,font_preset_test.go,button_active_states_test.go,decision_secondary_row_test.go,accent_polish_test.go}`, `docs/demo/`)**:
  - Added a zero-dependency pure-Canvas 2D chat share card studio (`web/share-card.{js,css}`) for Calico replies with 2x Retina PNG preview/download, Safari-safe Clipboard copy, context switching (with prompt / reply only / multi-select), automatic path/secret/IP masking, click-to-redact blocks, and an ISO/IEC 18004 QR colophon across all 12 coat × light/dark themes.
  - Added 6 official pet coat palettes (Border Calico, Shiba Inu, Husky, Russian Blue, Ragdoll, Black Cat) unified with calibrated semantic `--attn` / `--danger-fg` / sakura-pink `--like-fg` / sage `--ok-fg` two-layer button states (retiring the standalone Accent picker), plus 3 zero-dependency system reading font presets (`sans` / `serif` / `mono`) with anti-FOUC pre-paint restoration.
  - Eliminated the mobile soft-keyboard bottom gap and compacted the composer (~92pt reclaimed on iOS/Android), eliminated main-chat light-mode scroll text ghosting, grouped decision secondary actions onto a dedicated second row (with 400px desktop inline note cap), attached paired worker rows below Calico replies, lifted pinned eyebrows above the avatar row with solid filled pin icons, softened consecutive Calico reply hairlines, distinguished in-place reply receipts (`Replied:`), unified pure-fade local micro-motion, and preserved pasted rich hyperlinks as Markdown links in user bubbles.
- **Floating Notebook Active-Tab Progress, Phases, Auto-Refresh & Task Archive Guardrails (`internal/calico/{notebook.go,memapi.go,dream.go,handover.go,superapi.go,cli.go}`, `web/{i18n.js,css/*,js/{06-super-render.js,09-memory.js,10-inbox-timers-settings.js,16-notebook.js,18-worker-drawer.js}}`, `docs/demo/`)**:
  - Upgraded the Notebook "Active" tab with checklist progress rings (including a visible advancing arc on `0/N` active tasks), concise human-readable `phases[]` (`done` / `doing` / `todo`) with quiet footers and clean indentation, full `workers[]` attribution, uncovered ad-hoc worker footer folding, bidirectional sync between global expand/collapse and per-item overrides, and automatic refresh on background `memory/tasks/*.md` edits (`tasks_sig`).
  - Hardened Dream, Handover, and `ROUTER.md` task-archiving rules to prevent premature auto-archiving of active, pending-decision, or timer-backed tasks, and added atomic `POST /api/super/memory/task-state` with one-click Archive / Restore actions on Memory page task cards.
- **CLI, External Approval Contract, Live Screen Read, Startup Banner, Feishu Cards & Routines (`internal/calico/{cli.go,main.go,superapi.go,superapi_workers.go,super_loop.go,super_outbox.go,peer.go,feishu_inbound.go,feishu_cards.go,gitforge.go,briefing.go,chat_stream.go,dup_opts.go,smart_pending.go,approval.go}`, `web/{i18n.js,css/*,js/*}`, `docs/demo/`)**:
  - Unified live terminal screen reading for both hub and remote node workers into `GET /api/super/show/{id}?screen=1` (`lines`, `source`) and `calico show --screen [--lines N] [--source S] <worker>`; added `calico serve -name` (`CALICO_NAME`) custom hub display name and alias lookup in `calico list`; accepted trailing `--worker` in `calico report` and fixed `calico report` direct-settle occasionally missing sticky `done` state.
  - Aligned `ROUTER.md` and external channel guardrails (`peer`, `feishu`, `gitforge`) around explicit `--approval-action` / `--approval-target` / `--approve-opt` contracts, narrowed delegate-decision hiding to explicit external approvals, anchored `DELEGATE_OPT_DUP_RE` so multi-step options keep the delegate chip visible, and auto-superseded older same-topic option cards across reworded iterations and `<=5m` burst-inverted replies.
  - Deduplicated worker completion notifications across Router engine switches (`routerHandledTriggers`), eliminated false startup error banners on idle panes or bare `⚠` warnings while surfacing a single-line redacted `detail` on genuine startup errors, upgraded mobile Feishu decision cards (full-width buttons, numbered option legend for long options, 6000-rune head+tail body preservation), default-enabled the four official routines with one-time migration and noise guardrails, and balanced the default proactive check-in cadence.
- **OOM Memory Guard, Worker FSM Invariants, Quota Fallback, Subpath Plugin Updates & Router Reliability (`internal/calico/{mem_guard.go,herdr.go,super_workers.go,super_watchdog.go,super_delivery.go,worker_error.go,quota.go,quota_pool_match.go,local_plugins_install.go,local_plugins_updates.go,dream.go,cli.go}`, `web/{quota.js,js/*}`, `docs/install.sh`, `tools/router-ablation/`)**:
  - Added a zero-dependency cross-platform host/cgroup-v2 memory watchdog (`mem_guard.go`, `GET /api/node/memory`) with `SpawnWithTopic` circuit breaking, process-tree RSS runaway protection, Linux worker `oom_score_adj`, emergency lossless worker hibernation, `systemd-run --scope` `OOMPolicy=continue` (systemd >= v253), and a `docs/install.sh` guard avoiding bare `nohup herdr server` races on systemd hosts.
  - Centralized all `Worker.Status` transitions into `transitionWorkerStatusLocked` with FSM invariants, resolved 10 property/fuzz counterexamples across worker lifecycle, delivery spill boundaries, UTF-8 sanitization, and terminal screen classifiers, and added native Go fuzz/property suites and hot-path benchmarks.
  - Short-circuited retries on deterministic upstream content-block stream cuts in Claude Code workers via bounded JSONL tail inspection, scoped monorepo plugin update checks to subpath Git tree changes (`subpath_tree_hash`), unified model-to-quota-pool matching and added frequent recent-worker quota ring fallback (`recent_worker_usage`), preserved main and topic unreads across update reloads and SSE reconnects, and fixed search-jump offsets across anchor windows and iOS keyboard dismiss (`inplace_entries`).
  - Slimmed `ROUTER.md` (`<=8200 B`) with natural format-shape mappings while migrating mechanical routing/topic/`--check`+`--opt` rules into Go guards, added 30-day Dream cold-note read audits + `Code Guardrail TODOs`, and added an offline `tools/router-ablation/` evaluation harness.

### Client / API Changes

- **Unified Live Worker Screen Read (`GET /api/super/show/{id}`, `calico show`) — additive, backward compatible**:
  - `GET /api/super/show/{id}` adds optional query parameters `screen=1` (`true`/`yes`), `lines` (`1..2000`, default `80`, or `0` for `detection`), and `source` (`visible | recent-unwrapped | recent | detection`, default `visible` for `working`/`starting` workers and `recent_unwrapped` otherwise) to return live plain-text terminal screen output for both hub and remote node workers.
  - CLI `calico show` adds optional flags `--screen`, `--lines <N>`, and `--source <visible|recent-unwrapped|recent|detection>` (leading or trailing).
- **Hub Display Name & `calico report` CLI Compatibility (`calico serve`, `calico report`) — additive, backward compatible**:
  - `calico serve` adds optional flag `-name` (backed by `CALICO_NAME`, defaulting to hostname) to set the hub's default display name.
  - `calico report` now also accepts `--worker <name>` after positional text.
- **Queued Idle-Cutover Updates, Cancellation, Auto-Update & Synchronous Refresh (`POST /api/update`, `POST /api/update/cancel`, `GET /api/version`, `GET /api/devices`, `GET/POST /api/super/settings`, `GET /api/super` / SSE) — additive, backward compatible**:
  - `POST /api/update` may return HTTP `202 Accepted` (`{ok: true, queued: true, from, version, reason, download_state, router_blocked}`) when the Hub is busy with a Router turn, Dream, or Handover; added `POST /api/update/cancel` (`200 {ok: true, canceled, version}` or `409` if already restarting).
  - `GET /api/version?refresh=1[&force=1]` waits synchronously (up to 8s, with 30s/5s singleflight debounce) and returns additive `check_status` (`"ok" | "cached" | "error" | "timeout"`).
  - `GET /api/version`, `GET /api/devices`, `GET /api/super` (and SSE) expose optional `auto_update` (`bool`), `pending_update` (`PendingUpdateView`), and ephemeral `update_error` (`UpdateErrorView`); `GET/POST /api/super/settings` persists `auto_update` (default `true`); `msg_states[].reason` adds `"updating"`.
- **Notebook Active-Tab Progress, Phases, Task-State Move & Auto-Refresh (`GET /api/super/notebook`, `POST /api/super/memory/task-state`, `GET /api/super` / SSE) — additive, backward compatible**:
  - `GET /api/super/notebook` items in `tasks[]` add optional `kind` (`"task" | "ad_hoc"`), `ad_hoc` (`bool`), `workers` (`[{name, label, status}]`), `phases` (`[{text, status}]`, up to 4 items with `status` in `"done" | "doing" | "todo"`), `progress_done`, `progress_in_progress`, and `progress_total`, and supplement uncovered non-ended workers (`id: "w:<worker>"`) even when open task cards exist.
  - Added `POST /api/super/memory/task-state` (`{"path": "tasks/<slug>.md" | "tasks/done/<slug>.md", "state": "active" | "done"}`) returning `{ok: true, from, path, state, changed, renamed}` (`400`/`404`/`409` on invalid/missing/collision paths).
  - `GET /api/super` and SSE `super` snapshots add optional `tasks_sig` (`string`, omitted when no open task cards exist) summarizing open task files for notebook auto-refresh.
- **Startup Log Ready State & Redacted Error Detail (`GET /api/panes/{id}/chat` SSE `log` events) — additive, backward compatible**:
  - SSE `log` events for known agent/worker panes (while `structured: false`) now always include `alert` (`""`, `"auth"`, `"prompt"`, or `"error"`), add optional `ready: true` when idle at an interactive prompt with no auth wall, and add optional single-line redacted `detail` (`<=160` runes) when `alert == "error"`.
- **Anchor-Window In-Place Receipts, Quota Worker Usage & Node Memory (`GET /api/super/earlier`, `GET /api/quota`, `POST /api/quota/refresh`, SSE `quota`, `GET /api/node/memory`) — additive, backward compatible**:
  - `GET /api/super/earlier?anchor=<id>[&win=<N>]` adds optional `inplace_entries` (`[]*Entry`) returning all `in_place` user replies targeting entries in the anchor window.
  - `GET /api/quota`, `POST /api/quota/refresh`, and SSE `quota` add optional `recent_worker_usage` (`[]QuotaWorkerUsage`: `kind`, `quota_kind`, `model`, `machine`, `count`, `last_used_at`).
  - Added read-only Node tunnel endpoint `GET /api/node/memory` returning `HostMemorySample` and optional `tree_rss` map for Hub memory guard sampling.
- **Router CLI/API Input Guardrails (`POST /api/super/reply`, `POST /api/super/spawn`, `POST /api/super/send`) — validation hardening**:
  - Enforces mutual exclusion between `--check` and `--opt` on reply, rejects copied external channel routing tags in `spawn`/`send` briefs (ignoring code spans/fences/links), and normalizes explicit `--topic` values (stripping leading date/time prefixes, rejecting date/time-only topics, capping at 40 runes).
- **Breaking changes**: None.

---

## v0.4.3 (2026-12-06)

### Highlights

- **Opt-In Default Web Plugin Homepage & Service Auto-Start (`#17 by @patric-lynn`) (`internal/calico/{local_plugins.go,local_plugins_ops.go,local_plugins_probe.go,local_plugins_install.go,local_plugins_api.go,local_plugin_proxy.go,cli_plugin.go,server.go,store.go,super.go,superapi_settings.go,default_web_plugin_test.go}`, `web/`)**:
  - Added opt-in Hub-startup auto-start for local service plugins (`auto_start` in `.meta.json`, `POST /api/super/plugins/{id}/autostart`, `calico plugin autostart <id> [on|off]`, and Integrations toggle), plus opt-in default web plugin homepage redirection (`Settings.default_web_plugin`, `calico plugin default-web [id | --clear]`, safe `/?native=1` / `?pair` / `?peer_invite` escape hatches, loopback health/TCP fallback to native UI, and auto-clearing on plugin uninstall).
- **Worker `EndedAt` 12h Retention & Archived Workers in Cmd+K Read-Only Drawer (`#16 by @Sunny15151`) (`internal/calico/{store.go,super_loop.go,superapi.go,superapi_worker_stop.go,worker_gc.go,worker_error.go,ended_worker_report_test.go,sidebar_task_search_contract_test.go}`, `web/{cache.js,js/{05-calico-search.js,06-calico-asks-compose.js,11-sessions-prefs-devices.js,14-files-lightbox.js,15-drawer-shell-sidebar-dock.js,18-worker-drawer.js}}`)**:
  - Persisted `Worker.ended_at` (`markEnded`) across stop/gone/failure/GC paths so long-running workers (`>12h`) stay visible in `/api/super` for 12 hours after completion rather than vanishing immediately.
  - Surfaced archived Calico workers on demand in `Cmd+K` search and sidebar inline filter, opening archive-only runs in an isolated read-only Worker drawer (`archiveOnly` mode matched by session key so reused worker names never collide with live panes).
- **Unified FTS5 Search, Contentless Index & Fast History Queries (`internal/calico/{search_index.go,search_tokenize.go,super_search.go,memapi.go,db.go,store.go,search_fts_test.go}`)**:
  - Added a unified SQLite FTS5 index (`content=''`, `contentless_delete=1`) spanning chat entries, workers, topics, memory notes/dreams, and workspace files with incremental watermark reconciliation, shutdown-safe backfill, automatic WAL checkpoints, and 4 KB UTF-8 caps on archived worker bodies.
  - Extended `GET /api/super/search` with `scope` (`chat` / `worker` / `topic` / `memory` / `file` / `all`) and cursor pagination (`cursor` / `next_cursor`), ranking non-chat hits by BM25 + recency while preserving newest-first `chat` ordering; served `GET /api/super/memory/search` from the FTS5 index with compact snippet-only payloads by default (`summary_only=true`, opt-in `include_text=1` / `full=1`).
  - Rewrote `entryHistory` and sibling history queries to indexed `UNION ALL` merge plans, eliminating temporary B-tree sorts on `GET /api/super/earlier`.
- **Interactive UX Upgrades: Thinking-Effort Picker, Delegate-Decision Chip, Pending Micro-States, Quota Usage Footer & Timer Run History (`internal/calico/{msg_lifecycle.go,timer_runs.go,briefing.go,approval.go,superapi_timers.go,token_usage.go,quota.go}`, `web/{index.html,i18n.js,quota.js,quota.css,css/*,js/*}`, `docs/demo/`)**:
  - Added a segmented thinking-effort picker inside the Calico header popover (with localized effort chips and automatic idle handover on change) and a restrained token usage footer (today/7d totals plus a generic link to any installed usage plugin) in the Quota panel.
  - Added a lightweight `Your call` quick-delegate chip on multi-option `--opt` decision cards while keeping external-write approval tokens strictly human-activated (`Entry.approval_action`) and structural exemptions intact; polished tilted paw micro-states, frameless decision receipts, bidirectional GPU FLIP on option clicks, cross-floor jump-to-reply pills, and unread-return jump on send.
  - Added minimal pending-state micro-indicators (`queued` / `processing` / `missed`) with per-entry recovery on unclosed human messages (`msg_states`), restored the Automation Inbox tab, and added lightweight recent execution history (`runs`, up to 10 entries) for custom timers and built-in routines.
  - Surfaced clickable linked topics in the Worker drawer header (`#wd-topic-btn` / `#wd-topic-menu`), unified monochrome engine icons + friendly model/effort badges across views, rendered Hub auto-retry prompts as quiet timeline notices (`Kind="retry"`), hid noisy scrollbars, and hardened iOS/iPadOS viewport scale and keyboard-dismiss stability.
- **Plugin Update Checks, One-Click Update UI & Peer Loopback Guards (`internal/calico/{local_plugins_updates.go,local_plugins.go,local_plugins_install.go,local_plugins_validate.go,peer.go}`, `web/{i18n.js,css/04-integrations-peers.css,js/07-automation-integrations.js,js/08-peers.js}`, `docs/demo/`)**:
  - Added non-blocking periodic read-only plugin update checks (via optional `CALICO_PLUGIN_CATALOG_URL` HTTPS catalog, local manifest reads, or deduplicated `git ls-remote` with TTL caching and error backoff), persistent `RepoURL` fallback when local install paths move, `web_url` diff confirmation gates, and Web UI update badges + batch preview/apply modals.
  - Refused generating loopback-only Peer invite cards (`peer_loopback_only_generate`) and separated loopback-card pairing failures (`peer_loopback_card`) from self-pairing (`peer_self_add`) with localized guidance.
- **Worker Startup Hardening, Mid-Response Error Recovery & Hub Concurrency Guards (`internal/calico/{super_worker_runtime.go,super_workers.go,worker_error.go,worker_gc.go,trust.go,super_loop.go,super.go,feishu_card_sanitize.go}`)**:
  - Bound worker panes early during spawn, pre-trusted workspace directories for Claude bypass mode, recovered orphaned `starting` workers, and added a startup watchdog.
  - Closed silent-worker guard gaps, auto-distinguished mid-turn `calico report` updates from closing reports without suppressing error or background-task checks, recovered stale-working mid-response API errors with automatic retry, calmed auto-retrying workers in the sidebar while surfacing unread terminal errors and selectable drawer diagnostics (`retry_count`), and hardened Feishu card sanitization.
  - Hardened Hub concurrency via compile-time `changedLocked()` enforcement, deep-cloned published snapshots (`superStateWithLive` and `cloneStateForFlush`), and worker generation guards across `worker_gc.go` and stop/auth/quota handlers.
- **Performance, Memory-Stripped Serving & Modular Architecture Refactors (`internal/calico/{state_broadcaster.go,superapi*.go,chat_*.go,feishu_*.go,super_loop*.go,local_plugins_*.go}`, `web/{bundle.go,js/*,css/*}`, `internal/nodetest/`)**:
  - Added single-pass in-memory lexical stripping for served `/app.js`, `/app.css`, and `/index.html` inside `web.BundleFS` (zero build toolchain, keeping first-screen gzip transfer well within the 900 KB budget).
  - Decoupled `Super.mu` from SQLite flushes, split `stateBroadcaster` refreshes by event source with unified worker snapshot locking and slimmer ended-worker views, optimized incremental transcript todo scanning, sidebar topic takeover (`O(W+A)`), `drawThread` turn diffing, incremental rich-node hydration, and rAF SSE coalescing, and removed dead `#crew` DOM paths.
  - Split backend and frontend hotspots by domain (`superapi.go`, `chat.go`, `feishu_ws.go`, `local_plugins.go`, `super_loop.go`, `04-calico-chat.js`, `06-calico-onboarding-asks.js`, `12-agent-view.js`), converged `DrawerShell` / `ScrollController` / `anchorPopover()`, tokenized CSS overlay z-index layers, and added Node test memory/cycle caging (`internal/nodetest`) plus `herdr` systemd scope memory limits.

### Client / API Changes

- **Default Web Plugin Homepage & Service Auto-Start (`POST /api/super/plugins/{id}/autostart`, `GET/POST /api/super/settings`, `POST /api/login`, `GET /`, `GET /api/super/plugins`, `calico plugin`) — additive, backward compatible**:
  - Added `POST /api/super/plugins/{id}/autostart` (`{"auto_start": bool}`) and optional `LocalPluginView.auto_start` (`bool`); CLI adds `calico plugin autostart <id> [on|off]` and `calico plugin default-web [id | --clear] [--json]`.
  - `Settings` adds optional `default_web_plugin` (`string`); `POST /api/super/settings` validates eligible loopback web plugins (error code `"invalid_default_web_plugin"`), `POST /api/login` returns optional `redirect` (`"/plugins/<id>/"`), and authenticated browser `GET /` redirects to the healthy configured plugin unless bypassed (`/?native=1`, `?pair`, `?peer_invite`, or `X-Calico-Native`).
- **Unified Scoped Search & Memory Snippet Search (`GET /api/super/search`, `GET /api/super/memory/search`) — additive, backward compatible**:
  - `GET /api/super/search` adds optional `scope` (`"chat"` default, `"worker"`, `"topic"`, `"memory"`, `"file"`, `"all"`) and `cursor` query parameters; `SearchResult` adds optional `scope` and `next_cursor`; `SearchHit` adds optional `kind`, `title`, `thread`, `route`, and `score`.
  - `GET /api/super/memory/search` returns compact snippet-only hits (`summary_only: true`, `snippet`, `hits`, empty `text`) by default; pass `include_text=1` or `full=1` to include full file text.
- **Message Pending Lifecycle States & Approval Action Scope (`GET /api/super`, SSE `super`) — additive, backward compatible**:
  - `superView` adds optional `msg_states` (`map[string]MsgStateView`: `{state: "queued" | "processing" | "missed", reason?, since?}`) for active unclosed human `chat:main` entries; `RouterView` adds optional `router_busy` (`bool`) and `deliver_after` (`map[string]int64`).
  - `Entry` adds optional `approval_action` (`string`, `omitempty`) when scoped to an external-write approval token.
- **Worker/Agent Metadata, `ended_at` Retention, Retry Counts, Transcript Retry Kind & Ended View Slimming (`GET /api/state`, `GET /api/super`, `GET /api/history`, `GET /api/panes/{id}/events`, `GET /api/transcript`) — additive, backward compatible**:
  - `Worker` (`GET /api/super` / SSE `super`) adds optional `ended_at` (`time.Time`, `omitzero`) for 12h completion-based retention (falling back to `created_at` for legacy records); ended views tighten `last_report` clipping to 160 runes and clip `task` to 120 runes after 1 hour (`last_report_clipped: true`; full details remain at `GET /api/super/worker/{name}`).
  - `AgentView` (`GET /api/state` / SSE `state`) adds optional `model` (`string`), `effort` (`string`), and `retry_count` (`int`); `Ended` (`GET /api/history`) adds optional `model` and `effort`.
  - Transcript `Message.kind` adds `"retry"` for Hub-injected automatic retry/resume prompts.
- **Timer & Routine Run History (`GET /api/super/timers`) — additive, backward compatible**:
  - `Timer` adds optional `runs` (`[]TimerRun`, newest first, max 10: `{trigger_id?, fired_at, ended_at?, status, summary?, entry_id?}`); `GET /api/super/timers` adds `routine_runs` (`map[string][]TimerRun`).
- **Quota Token Usage & Usage-Plugin Link (`GET /api/quota`, SSE `quota`) — additive, backward compatible**:
  - `QuotaSnapshot` and `MachineQuota` add optional `token_usage` (`{today_tokens?, week_tokens?}`); `QuotaSnapshot` adds optional `usage_link` (`{plugin_id?, name, url}`) auto-discovered from installed usage plugins.
- **Plugin Update Check Fields (`GET /api/super/plugins`) — additive, backward compatible**:
  - `LocalPluginView` adds optional `latest_version`, `update_available` (`bool`), and `update_check_error`; `LocalPluginsSummary` adds optional `update_available` (`int`).
- **Peer Invite Structured Error Codes (`POST /api/super/peers/invite`, `POST /api/super/peers/pair`) — additive, backward compatible**:
  - Error responses add stable `code` values (`"peer_loopback_only_generate"`, `"peer_loopback_card"`, `"peer_self_add"`) alongside human-readable messages.
- **Breaking changes**: None.

---

## v0.4.2 (2026-12-05)

### Highlights

- **Plugin Timeout & CLI Auth Auto Self-Healing (`#18 by @patric-lynn`) (`internal/calico/{local_plugins.go,gitforge.go,gitforge_github.go,integration.go,local_plugins_probe_timeout_test.go,gitforge_github_test.go,integration_test.go}`)**:
  - Added single-flight staggered exponential backoff self-healing (`15s → 30s → 60s → 5m`, capped at 6 attempts) for local plugins entering `error` due to transient probe timeouts, capped background SWR/self-heal probe concurrency (`swrProbeSem = 2`) to avoid thundering-herd timeouts, and cleared/notified UI immediately upon recovery or manual refresh.
  - Classified `gh auth token` timeouts and temporary OS keychain/keyring locks as transient retryable errors instead of tripping permanent `ErrAuthFailed`, and added quiet half-open probing (`5m` default) in `IntegrationManager.runLoop()` so CLI-backed integrations automatically recover to `HealthConnected` once re-authenticated or unlocked.
- **Minimal UX Overhaul, Unified Settings & Automatic Model-Switch Handover (`internal/calico/{handover.go,dream.go,super_loop.go,superapi.go,cli.go,minimal_ux_six_items_test.go,prefs_notify_overwrite_test.go,sidebar_error_retire_test.go}`, `web/{index.html,i18n.js,quota.js,css/*,js/*}`, `docs/demo/`)**:
  - Quieted `chat:main` by suppressing raw worker report echo lines and internal maintenance notices (dream/handover/nudge events) while preserving dispatch bars, peer events, and Calico replies.
  - Consolidated Calico/dispatch, Notifications & Channels, and Appearance & Devices into a 3-tab unified Settings view (`#/prefs`), tucked secondary header controls (quota, terminal, restart, pause/resume, update, settings) into a collapsible maintenance fold inside the Calico header popover, and synced cross-panel `notify_level` saves into active settings autosaver bases so unrelated saves never overwrite notification preferences.
  - Streamlined Sidebar "Working" items (removing hover close/thread clutter, auto-retiring read-done workers on drawer close and read/superseded stopped error workers into Strays while keeping `retrying` workers visible and Notebook "In Progress" untouched), tightened the Worker drawer header to a 2-line `status · engine · model` layout with details tucked under "More", and fixed hover action bar visibility on jump-highlighted messages.
  - Saving a changed Router engine/model/effort immediately wakes the router loop and silently triggers background memory handover (or restart when no session is active) in the first safe idle window without interrupting active turns, queued triggers, or typing users.
- **Silent-Ack Feedback & Bare Worker Name Auto-Linking (`internal/calico/{store.go,super.go,super_loop.go,super_router.go,superapi.go,silent_ack_test.go}`, `web/{cache.js,css/06-rich-rendering-motion.css,js/04-calico-chat.js,js/19-markdown-visuals.js}`, `internal/calico/bare_worker_link_test.go`)**:
  - Persisted `Entry.silent_ack` and emitted ephemeral `router.silent_ack` when a human `chat:main` turn settles cleanly without a visible Calico reply, displaying an in-place "Noted" transition and subtle monochrome paw mark (cleared if Calico replies later).
  - Automatically rendered bare known worker names in chat messages as clickable worker chips while skipping URLs, inline code, and existing links.
- **CLI Auth-Wall Precision, Region-400 Silent Retry & Attachment Receipt Dedup (`internal/calico/{cli_auth.go,worker_error.go,engine_switch.go,onboarding.go,server.go,super.go,super_loop.go,super_router.go,super_worker_runtime.go,super_workers.go,cli_auth_test.go,router_retry_test.go,upload_dup_pill_test.go,worker_error_test.go}`, `web/{i18n.js,js/*}`, `docs/demo/`)**:
  - Eliminated cross-session CLI auth-wall false positives via context-aware `detectCLIAuthWallEx` (router prompt anchoring, ignore spans, tool header/source/regex exclusions, redacted worker auth trigger summaries) and a 2.5s double-tick live confirmation window.
  - Added a single 2.5s silent auto-retry for region-restricted 400 (`FAILED_PRECONDITION`) errors on both Router and Workers, plus a bilingual plain-language fallback notice card with one-click retry and switch-engine actions preserving queued messages.
  - Deduplicated in-place option replies with attachments and stripped local file paths from `.reply-receipt` titles and expanded notes via a shared normalizer while preserving backend storage contracts.
- **Worker Runtime, Long-Turn Transcript Stability & Symlink Path Hardening (`internal/calico/{background.go,worker_gc.go,chat.go,history.go,local_plugins.go,super_worker_runtime.go,worker_blocked_activity_test.go,worker_long_turn_flicker_test.go,worker_earlier_terminal_test.go,local_plugins_test.go}`, `web/js/{12-agent-view.js,18-worker-drawer.js}`)**:
  - Tracked terminal revision and screen progress hash while bypass-mode workers report `blocked` so active tool execution delays false human confirmation cards; recognized background `monitor(s)` alongside `shell(s)` in idle footers and worker GC.
  - Added bounded long-turn tail lookback (`240` messages / `4 MiB`) in `transcript.openTail()` / `update()` and cached earlier-page prefix matching across SSE reconnects/switches to prevent long-turn flicker and white flashes.
  - Made `GET /api/panes/{id}/earlier` return `code: "pane_agent_gone"` on `404` to stop repeated upward-scroll error toasts on ended panes, resolved standalone TUI plugin kinds via `detect_as` in `GET /api/transcript`, routed ended worker drawers directly to archived transcript history, and resolved symlinked home ancestors for not-yet-created plugin subpaths (`evalSymlinksLoose`).

### Client / API Changes

- **Silent-Ack Fields (`GET /api/super`, SSE `super` snapshots) — additive, backward compatible**:
  - `Entry` adds optional `silent_ack` (`bool`, `omitempty`), persisted in SQLite on unanswered human `chat:main` messages / resolved option receipts absorbed cleanly without a visible reply.
  - `RouterView` adds optional ephemeral `silent_ack` (`{seq: uint64, entries?: string[], at: string}`, ~15s TTL) for live in-place "Noted" UI transitions.
- **Region-Restricted Router Error Code (`GET /api/super`, `POST /api/super/router/switch`) — additive, backward compatible**:
  - `RouterError.code` adds `"region"` for geographic/region-restricted 400 failures after the single 2.5s silent retry; `POST /api/super/router/switch` handles `"region"` errors with direct deterministic engine switching preserving queued messages.
- **Dead-Pane Pagination Code & TUI Plugin Transcript Resolution (`GET /api/panes/{id}/earlier`, `GET /api/transcript`) — additive, backward compatible**:
  - `GET /api/panes/{id}/earlier` adds `"code": "pane_agent_gone"` to its `404` JSON response when the pane no longer has an active agent so clients treat upward pagination as terminal.
  - `GET /api/transcript?kind=<kind>&session=<id>` resolves standalone TUI plugin kinds via `detect_as` to their underlying transcript format.
- **Automatic Idle Handover on Router Model Save (`POST /api/super/settings`) — behavioral refinement, backward compatible**:
  - Persisting a changed Router engine/model/effort immediately wakes the router loop to perform silent background handover (or restart when no active session exists) in the next safe idle window.
- **Breaking changes**: None.

---

## v0.4.1 (2026-12-05)

### Highlights

- **Engine-Agnostic Adaptive Idle Cold-Cache Baseline & Silent Rotation (`internal/calico/{handover.go,super.go,super_router.go,super_loop.go,dream.go,router_token_burn_test.go}`)**:
  - Sampled each freshly launched or rotated Router session's first non-zero context usage as `baselineTokens` (resetting and re-arming cleanly on session rotation, and falling back to policy floor thresholds when adopting an existing session across a Hub restart: `80K` for short-TTL Claude sessions, `48K` for other short-TTL engines, and `100K` for long-TTL `>= 60m` sessions).
  - Triggered idle cold-cache rotation past the engine/declared prompt-cache TTL only after substantial net context growth beyond the startup baseline (`effectiveMin = max(floorMin, baselineTokens + 30000, baselineTokens * 3 / 2)`), eliminating cold-cache churn right after startup across lightweight and heavy-MCP engines alike while preserving declared `cache_ttl` and capacity handover behavior.
  - Made routine idle cold-cache rotation silent in `chat:main` (omitting grey `event`/`info` notice entries on the success path) while retaining backend logs, unflushed session archiving, one-shot startup transcript pointers, and error notices on restart failure.
- **Hub Self-Update Dream Deferral Before Restart (`internal/calico/{updates.go,dream.go,super.go,super_router.go,updates_test.go}`)**:
  - Coordinated Hub self-update reservation and pre-`exec` restart with live dream state (`sp.dream` / `active_dream`), gracefully waiting up to 3 minutes (with `context` cancellation support and non-deadlocking timeout bounds) for an in-progress dream to finalize `dreams/` journals and clear `active_dream` before restarting.
  - Suppressed redundant Router launches at dream finalization while a Hub self-update restart is waiting and flushed dirty SQLite state prior to `syscall.Exec`.

### Client / API Changes

- None (pure backend runtime hardening; no HTTP API, SSE, JSON schema, or CLI contract changes).

---

## v0.4.0 (2026-12-05)

### Highlights

- **Native Windows Codex Workers from WSL2 (`#15 by @yingxu95827`) (`internal/calico/{windows_codex.go,windows_codex_test.go,agents.go,cli.go,super_workers.go,super_worker_runtime.go,worker_liveness.go}`, `docs/windows-codex.md`, `web/`)**:
  - Added first-class `windows-codex` agent kind enabling WSL2 hubs and nodes to launch, monitor, and interact with native Windows `codex.exe` workers via `wslpath` translation and `WSLENV` bridging, hardened with liveness detection, stderr logging, race safety, launcher labels, and setup documentation (`docs/windows-codex.md`).
- **Hub Transport, Broadcaster & 60 FPS Streaming Overhaul (`internal/calico/{api_gzip.go,state_broadcaster.go,local_plugin_proxy.go,superapi.go,server.go,chat.go,worker_stream_60fps_test.go}`, `web/js/{12a-stream-pacer.js,19a-markdown-stream.js,04-calico-chat.js,12-agent-view.js,18-worker-drawer.js}`, `web/bundle.go`, `docs/demo/`)**:
  - Added automatic HTTP gzip compression across `/api/*` JSON/NDJSON/SSE responses (`api_gzip.go`) and `/plugins/{id}/*` reverse-proxy egress with weak ETag / `If-None-Match` (`304 Not Modified`) caching (`local_plugin_proxy.go`).
  - Introduced a shared snapshot broadcaster (`state_broadcaster.go`) with concurrent `herdr` snapshot fetches, ETag caching on `/api/state` and `/api/super`, and `super_etag` / `state_etag` SSE handshake deduplication to eliminate redundant serialization and reconnect payloads.
  - Added bidirectional anchor-window (`anchor`+`win`) and forward (`after`+`limit`) main-chat pagination with bounded sliding windows and `content-visibility: auto`, paired with a 60 FPS worker report streaming pacer (`12a-stream-pacer.js`), frozen Markdown tail (`19a-markdown-stream.js`), incremental `append_text` transcript patches, birth reveals, two-tier catchup, and rAF patch coalescing.
- **Deferred External-Write Approval Tokens, Always-On Memory Guardrails & Runtime/Plugin Hardening (`internal/calico/{approval.go,memory.go,dream.go,handover.go,router_context_window.go,agent_plugin.go,local_plugins.go,quota.go,super_router.go,herdr.go,cli.go,always_on_guardrails_test.go,herdr_cgroup_test.go,local_plugins_probe_timeout_test.go}`, `docs/install.sh`)**:
  - Enforced human-activated, single-use deferred approval tokens (`approval.go`) bound to `--opt` decision cards (`--approval-action`, `--approval-target`, `--approve-opt`) before executing external write operations (`feishu reply`, `forge comment`, `peer send`), persisted in SQLite with live SSE validation and automatic revocation on decline or dismissal.
  - Added `memory/tasks/index.md` auto-indexing, memory budget guardrails, a unified `ROUTER.md` master with relative CLI mirror symlinks, handover-restart self-heal race guards, cold-start memory path resolution, and `herdr` server isolation inside a `systemd` user scope (`KillMode=process`) so Hub restarts preserve live workers.
  - Resolved `quota_kind`, `context_window`, `auto_compact_window`, and `cache_ttl` across TUI proxy plugins, `detect_as` sessions, and custom engine launch overrides; tolerated transient plugin probe timeouts; muted unavailable quota errors instead of showing out-of-quota; and fixed custom Codex auto-delivery, default-model effort fallback, and enriched `calico show` output.
- **3-Tab Notebook with Pins, Two-Line Topbar, Worker Clarity & Chat Polish (`web/{index.html,i18n.js,quota.js,quota.css,css/*,js/*}`, `internal/calico/{superapi.go,lark.go,worker_error.go,titles.go,cli_auth.go,chat_polish_html_fold_test.go,topbar_two_line_decouple_test.go,thinking_timing_and_confirm_clear_test.go,worker_boot_and_progress_test.go,v040_final_fixes_test.go}`, `docs/demo/`)**:
  - Integrated pinned messages into a 3-tab Notebook (`16a-notebook-pins.js`, `16b-notebook-morph.js`) with progress rings, pure-GPU morph transitions, pinned stuck/pending urgency sorting, jump-highlight locating (wrapping the Calico avatar cleanly), always-expanded notebook drawer sections, and single-line tab rows.
  - Decoupled the main-chat topbar into two-line status and model tracks; added edge-triggered topic quote bars, 40 bilingual shuffle-bag thinking phrases, zero-shift floating message action bars (desktop reacted hover & touch in-gap reveal), long user message folding, HTML-card preview ghost prevention, lighter engine brand SVGs, onboarding quick model pick / settings deep-link polish, and elimination of duplicate Feishu card `header.subtitle` text.
  - Hardened main-chat unread anchoring, badge/overlay/read sync, thinking-state timing continuity (decoupling queued vs active replies and isolating background turn status), worker CLI login timeout detection, raw terminal startup leak prevention, terminal status detection, sidebar todo progress ratios, neutral `ask_silenced` worker badges, silent auto-hibernation, bridge title sanitization, and settling interrupted tools on ended workers.
- **macOS Desktop, iPadOS 26 Safari & Mobile Stability (`web/{css/*,js/*}`, `internal/calico/{ipad_kb_dismiss_flash_test.go,chat_scroll_glitch_test.go,main_unread_anchor_p0p1_test.go,v040_final_fixes_test.go}`, `docs/demo/`)**:
  - Eliminated iPadOS 26 Safari white flashes, keyboard-dismiss viewport bounces, coarse-pointer input zoom, rubber-band anchor loss, and older-load scroll cascades.
  - Eliminated macOS desktop main-chat scroll glitches and GPU layer cascades, stabilized mobile mid-unread scroll anchors and quote visibility, and kept first-screen gzipped assets within the 860 KiB budget.

### Client / API Changes

- **Deferred Approval Tokens for External Write Endpoints (`POST /api/super/feishu/reply`, `POST /api/super/forge/comment`, `POST /api/super/peers/{id}/send`, `POST /api/super/reply`) — Breaking / Security Enforcement**:
  - External write endpoints now require a Hub-issued, human-activated single-use approval token (`confirm: "<token>"` or `approval_token: "<token>"`); passing a bare boolean `confirm: true` without an active token now returns `403 Forbidden` with structured error `code` (`approval_required`, `approval_invalid`, `approval_pending`, `approval_revoked`, `approval_used`, `approval_expired`, `approval_scope_mismatch`, `approval_target_mismatch`).
  - `POST /api/super/reply` accepts optional `approval_action` (`"feishu_reply" | "forge_comment" | "peer_send"`), `approval_target` (`string`), and `approval_options` (`[]string`), returning `approval_pending: true` when scoped on `--opt` cards.
  - `Trigger` adds optional `approval_token` (`string`, `omitempty`) populated when the human selects an approving `--opt` option.
  - CLI updates: `calico reply` adds `--approval-action`, `--approval-target`, and repeatable `--approve-opt`; `calico feishu reply`, `calico forge comment`, and `calico peer send` accept `--confirm=<approval_token>` or `--approval-token <token>`.
- **New Agent Kind: `windows-codex` (additive, backward compatible)**:
  - Added `windows-codex` (`Windows Codex` / `codex.exe`) across `POST /api/super/spawn`, `POST /api/agents/start`, `calico spawn --kind windows-codex`, and `/api/models` on WSL2 hosts.
- **API/SSE Gzip Compression, ETag Caching & SSE Handshake Deduplication (additive, backward compatible)**:
  - `/api/*` JSON/NDJSON/SSE responses and `/plugins/{id}/*` proxied responses automatically serve `Content-Encoding: gzip` (weakening strong ETags to `W/"..."` per RFC 9110) when `Accept-Encoding: gzip` is sent; proxied plugin HTML responses also emit weak ETags and honor `If-None-Match` (`304 Not Modified`).
  - `GET /api/state` and `GET /api/super` emit `ETag` and honor `If-None-Match` (`304 Not Modified`).
  - `GET /api/events` accepts optional `super_etag` and `state_etag` query parameters (and `GET /api/super/events` accepts optional `super_etag`) to skip redundant initial SSE frames when the client already holds the matching snapshot; SSE `super` and `state` frames include `id:` set to the snapshot ETag.
- **Bidirectional Main-Chat Pagination & Incremental Transcript Streaming Patches (additive, backward compatible)**:
  - `GET /api/super/earlier` adds bidirectional anchor mode (`anchor=<entryID>&win=<N>`, default `120`, max `200`) and forward mode (`after=<entryID>&limit=<N>`, default `80`, max `200`) alongside existing `before=<entryID>[&limit=<N>|&until=<entryID>]`; responses add `has_older`, `has_newer`, `oldest_id`, and `newest_id` while preserving `entries` and `more`.
  - Pane transcript SSE `msgs` patches (`GET /api/panes/{id}/events`) add optional append-only text delta fields `pos` (`*int`) and `append_text` (`string`) when only the tail message text grows; `Message.status` adds `"interrupted"` and `"canceled"`.
- **Agent/Plugin Metadata, Quota Mapping, Todo Progress & Router/Worker View Fields (additive, backward compatible)**:
  - `Agent` (`GET /api/state`) adds optional `todo` (`*TodoProgress`: `done`, `total`, `step?`, `current?`) for live sidebar progress; `Worker` (`GET /api/super`) adds optional `ask_silenced` (`bool`); `RouterView` adds optional `quota_kind` (`string`) and `queued_chat` (`bool`).
  - `AgentQuota` (`GET /api/quota`) and plugin `status_cmd` quota payloads add optional `agent_kinds` (`[]string`) for proxy-plugin quota resolution.
  - `plugin.json` manifests, `EngineLaunchOverride` (`GET/POST /api/super/settings`), `AgentPluginView`, `ModelCatalog`, and `ModelOpt` (`GET /api/models`) add optional `quota_kind`, `context_window`, `auto_compact_window`, `cache_ttl`, and `status_timeout_sec` (with `status_cmd` also accepting `context_window` / `auto_compact_window` / `launch`).
- **Breaking changes**: External write endpoints (`POST /api/super/feishu/reply`, `POST /api/super/forge/comment`, `POST /api/super/peers/{id}/send`) and their corresponding CLI commands now require an active human-approved `approval_token` instead of a bare boolean `confirm: true` (`403 Forbidden`, `code: "approval_required"`). All other routes, query parameters, SSE deltas, headers, and JSON fields are strictly additive and backward compatible.

---

## v0.3.36 (2026-12-04)

### Highlights

- **Router Token-Burn Controls, Per-Engine Idle Cold-Cache Rotation & L2/L3 Progressive Memory (`internal/calico/{handover.go,context.go,super_router.go,super_loop.go,memory.go,dream.go,cli.go,okr.go,history.go,router_token_burn_test.go,router_delivery_ack_test.go,progressive_memory_layers_test.go}`)**:
  - Curbed Router token consumption by writing a single active-engine instruction mirror, raising the auto-handover cap from 100K to 150K tokens, and scoping idle cold-cache rotation per engine/session cache retention (`60m / 100K` for Antigravity and Claude sessions with observed 1h ephemeral cache; `5m / 48K` default for Codex and standard sessions) with one-shot startup continuity pointers and prioritized Dream ingestion of unflushed archived sessions.
  - Added dual-track adaptive debounce (instant `0ms` dispatch for one-click `--opt` picks; brief hold while typing or uploading via `POST /api/super/typing`), quieter wakeups, and post-delivery consumption acknowledgement with supplemental Enter / auto-retry and `routerSettled()` guards so unconsumed prompts are never silently dropped.
  - Introduced L2/L3 progressive memory layers (concise `notes/<topic>.md` quick-reference cards, `notes/archive/<topic>-history.md` for long histories, top-level-only `notes/index.md` with Dream auto-archiving), moved `memory/okr.md` to on-demand reads outside the startup 10 KB budget (single-row Markdown fold in Memory), and refined `ROUTER.md` attention-first guidance, per-task `--topic` naming, and tighter decision-card prompts.
- **4th Official Proactive Check-in Routine, Unified Pending Queue & Independent Pin (`internal/calico/{briefing.go,smart_pending.go,super_outbox.go,superapi.go,store.go,db.go,briefing_test.go,unified_pending_bar_test.go,pending_test.go,later_pending_ui_test.go}`, `web/js/{06a-pending-queue.js,06-calico-onboarding-asks.js,10-inbox-timers-settings.js,17-thread-drawer.js}`, `docs/demo/`)**:
  - Added **Proactive Check-in** (`主动参谋`) as the 4th opt-in built-in recommended routine (default disabled, daytime window `09:00–22:00`, configurable `1–12h` cadence and optional custom prompt) driven by a zero-token Go signal gate (`okr.md`, `tasks/`, worker progress, triggers, human messages with anti-self-echo) and SQLite-persisted anti-repeat silence across Hub restarts.
  - Unified the main-chat pending queue (`--opt` and `--check` within a 24h active window, extracted into `06a-pending-queue.js`), persisted `pending_ids` beyond the 600-entry in-memory window with SQLite lookup fallback, pruned stale and replied pending chains cleanly, added `--reversible` / `POST /api/super/apply-recommended` reversible batch apply, and kept **Pin** (`PinnedItem`) as an independent non-expiring reference/archive list outside active pending badges.
- **60 FPS Desktop/iPad Motion, Compact `60/180/80` Chat Window & Mobile/iPad Polish (`web/{index.html,i18n.js,cache.js,css/*,js/*}`, `internal/calico/{super_topics.go,superapi.go,sidebars_60fps_perf_test.go,chat_window_trim_test.go,ios_kb_gap_and_jump_btn_test.go,sidebar_strays_collapse_test.go}`, `docs/demo/`)**:
  - Achieved 60 FPS desktop sidebar, notebook, and drawer toggle transitions with unified pure-GPU gentle micro-motion (`transform`/`opacity`, zero reflow), right-pinned zero-clip drawer resizing across Worker/Markdown/Thread drawers, lightweight softened Automation typography without tab-switch white flashes, and quiet scrollbars.
  - Tightened the initial main-chat snapshot window to `60/180/80` (default / unread cap / earlier page) with server-computed `topics` summaries preserving Notebook threads beyond the initial slice, auto-trimmed older off-screen DOM at the bottom, isolated main-chat overlap layers to eliminate upward-scroll text glitches and GPU layer explosions, and sliced cold Memory and Worker drawer first-paints within the 860 KiB gzipped first-screen budget.
  - Healed stuck iOS keyboard bottom gaps, mobile jump-button overlap, and iPad lag/cutoff/ghost bars; promoted Notebook Plans into a standalone persistent **Goals** section with anchor-scrolling OKR preview; renamed the sidebar external sessions group to **Strays** (`散养会话`) with persisted collapse; quieted browser notifications (`01b-notify-triage.js`) and aligned notebook thread headers and pending badges cleanly.
- **Worker Streaming Continuity, On-Demand Full Ended Reports, Safe Close & Early CLI Sign-in Detection (`internal/calico/{chat.go,superapi.go,cli_auth.go,server.go,onboarding.go,worker_error.go,worker_switch_stream_test.go,wd_loading_jitter_test.go,session_close_ux_test.go,cli_auth_test.go,worker_capsule_click_test.go}`, `web/js/{12-agent-view.js,18-worker-drawer.js,20-input-menus-boot.js}`, `docs/demo/`)**:
  - Preserved immediate streaming renders on worker switch, eliminated Worker drawer loading jitter, calmed top-load (`loadEarlier`) pacing with minimum loader dwell and single-turn prepend reveals, and made worker tool capsules clickable.
  - Added `GET /api/super/worker/{name}` for on-demand unslimmed worker detail and archived history when `/api/super` clips ended `last_report` / `last_error`, paired with direct `worker.session` transcript lookup (surviving history eviction and ACP/plugin fallback).
  - Added session close controls, aligned idle herd states, rolled back worker state on `workspace.close` failures to prevent orphan panes, and added early unsigned-in underlying CLI detection (`cli_auth.go`) clearly distinguishing terminal CLI login (`agy`, `claude auth login`, `codex login`, `cursor-agent login`) from Calico sign-in.
- **Feishu Mention-Free Thread Follow-Ups, Reachable External Card Links, SWR Plugin Probes & Pals Invite Polish (`internal/calico/{feishu_ws.go,hub_url.go,local_plugins.go,db.go,feishu_card_url_test.go,v0336_peer_invite_ux_test.go}`, `web/js/{07-automation-integrations.js,08-peers.js}`, `docs/join/index.html`)**:
  - Enabled mention-free follow-ups by allowlisted users in `group_mention_only=true` Feishu groups inside threads (`thread_id`/`root_id`) Calico already joined or when directly quoting (`parent_id`) Calico's messages (persisted in SQLite `feishu_group_threads`), while keeping read-only feedback groups strictly guarded and closing a card-action resolution race.
  - Resolved reachable non-loopback Hub URLs (`hub_url.go`) for Feishu/Lark "Open Calico" card buttons so loopback browsers/PWAs never emit unreachable `127.0.0.1` links (and loopback-only Hubs cleanly omit unreachable external buttons).
  - Added SWR + singleflight plugin status probing with Hub startup warmup (`LocalPluginManager.StartWarmup`) and decoupled Integrations rendering; added port-forwarding fallback, Calico command copy, and revoked re-pair polish to Calico's Pals invite/join flow.

### Client / API Changes

- **On-Demand Worker Detail, Reversible Batch Apply, Typing Heartbeat & Pin/Later Compatibility (new/additive, backward compatible)**:
  - Added `GET /api/super/worker/{name}` returning full unslimmed `worker` detail (`task`, `last_report`, `last_error`, `session`) plus optional archived `history` (`Ended`); slimmed ended `Worker` objects in `GET /api/super` and SSE `super` snapshots add optional `last_report_clipped` and `last_error_clipped` (`bool`, `omitempty`).
  - Added `POST /api/super/apply-recommended` accepting optional `{thread?, ids?}` and returning `{ok, applied, count}` (or `400` if rejected) to batch-apply the recommended first option of eligible reversible `--opt` pending items.
  - Added `POST /api/super/typing` accepting `{active?, uploading?}` as a lightweight Web UI composing/upload heartbeat for adaptive router debounce.
  - Added `POST /api/super/later` (`{id, on}`) as a one-release compatibility alias for `POST /api/super/pin`; `POST /api/super/pin` now accepts either `pinned` or `on` (`*bool`) and returns `{ok, pinned, on}`.
- **Compact `GET /api/super` Window, Topic Summaries & Pending/Pin Fields (additive, backward compatible)**:
  - Tightened `GET /api/super` / SSE `super` initial `entries` window from `200 / 500` to `60` default / `180` unread cap (and `GET /api/super/earlier` page size from `120` to `80`).
  - Added optional `topics` (`[]SuperTopicView`: `root_id`, `latest_id`, `latest_at`, `latest_role`, `topic`, `title`, `preview`, `total_count`, `reply_count`, `pending_ids`, `pending_kind`, `workers`, `has_in_place`) to `superView` when older entries exist before `entries[0]`.
  - `PendingItem` adds optional `topic`, `reversible`, and `kind` (`"opt" | "check"`); `PinnedItem` adds optional `topic`; `Entry` adds optional `reversible` (`bool`, `omitempty`).
- **Proactive Check-in Routine Settings (`GET`/`POST /api/super/settings`, additive, backward compatible)**:
  - `settings` adds optional `proactive_checkin` (`{enabled, start_at, end_at, interval_hours, prompt?}`, default `{enabled: false, start_at: "09:00", end_at: "22:00", interval_hours: 3}`); older clients omitting `proactive_checkin` preserve saved configuration unchanged.
  - `RoutineConfig` adds optional `start_at`, `end_at`, `interval_hours`, and `prompt`; `RoutineRun` adds optional `last_triggered_at` and `standing_keys`.
- **CLI Auth Error Fields, Safe Stop Rollback & Minor Additive Fields (backward compatible)**:
  - `RouterErrorView` adds optional `reason` (e.g. `"not_signed_in"`) and `login_cmd` (`string`, `omitempty`) when an underlying CLI requires terminal sign-in.
  - `POST /api/super/reply` accepts optional `reversible` (`bool`); CLI adds `calico reply --reversible`.
  - `POST /api/super/stop` now returns HTTP `409 Conflict` / `502 Bad Gateway` with `{error, failed_workspaces}` and rolls back worker state if `workspace.close` fails.
  - `Trigger` (`GET /api/super/triggers`) adds optional `immediate` (`bool`) and `channel` (`string`); `Ended` (`GET /api/history`) adds optional `unflushed` (`bool`); `OKRObjective` (`GET /api/super/notebook`) adds optional `line` (`int`); `memory/okr.md` is now read on demand and omitted from startup/summary up-front file lists.
- **Breaking changes**: None (all new routes, optional JSON fields, and CLI flags are strictly additive and backward compatible; initial `/api/super` entry slice is compacted to 60 with `earlier: true` and `topics` preserved).

---

## v0.3.35 (2026-12-03)

### Highlights

- **Modular Architecture Split: `super.go` → 8 Domain Files & Native `web/js/` (21) + `web/css/` (10) Modules (`internal/calico/{super.go,super_loop.go,super_router.go,super_workers.go,super_worker_runtime.go,super_quotes.go,super_topics.go,super_outbox.go}`, `web/{bundle.go,bundle_test.go,embed.go,js/*,css/*}`, `scripts/{demo.sh,web-bundle.cjs}`)**:
  - Split monolithic `super.go` into 8 cohesive domain files and split `web/app.js` / `web/app.css` into 21 standalone-valid JS modules and 10 ordered CSS modules with zero build tools and zero behavioral changes.
  - Assembled virtual `/app.js` and `/app.css` lazily in memory inside `web.FS`, preserving single-binary `go:embed`, TDZ-safe hoisted IIFE scope, HTTP caching/Range support, synced `docs/demo/` output, and the 860 KiB first-screen gzip budget.
- **Feishu Card Header Hierarchy, External-Origin Push Exemption & 5-Emoji Ack Reactions (`internal/calico/{lark.go,feishu_ws.go,super.go,super_outbox.go,super_topics.go,store.go,lark_test.go,feishu_card_subtitle_test.go,feishu_card_topic_test.go,external_origin_notify_test.go,feishu_ws_test.go}`)**:
  - Upgraded Feishu Card 2.0 headers: normal cards promote the short topic (or concise multi-topic join) to `header.title` and show single-line context (readable Worker label > quote summary > Markdown/path/ID-stripped first sentence) or batch progress count in `header.subtitle`.
  - Removed the redundant `Calico · ` prefix from orange/red/grey status card headers across pushes, button callbacks, and web-resolved `PATCH` syncs: tagged cards now merge directly into `<topic> · 需要你` / `<topic> · 出错了` / `<topic> · 已处理` (with compact multi-topic batch rules), untagged cards fall back cleanly to `需要你` / `出错了` / `已处理`, and `header.subtitle` gets full-line width for context or pending counts (`待你拍板（N 项）` / `出错（N 项）`).
  - Exempted external-origin replies (Feishu DM/group messages and `/api/super/say` with external `source_channel`) from 75s Web-active suppression and quiet-mode filtering while keeping Web-origin notices quiet and deduplicated.
  - Added randomized async acknowledgement reactions across 5 official Feishu emojis (`OK`, `Get`, `OnIt`, `SALUTE`, `Typing`) shared by DMs and feedback-group `@` mentions.
- **Minimalist Paper Memory Page, Light OKR Plans in Notebook & 50:50 Wide Drawer with 60 FPS GPU FLIP (`web/{index.html,i18n.js,js/{09-memory.js,15-drawer-shell-sidebar-dock.js,16-notebook.js,17-thread-drawer.js,18-worker-drawer.js},css/{02-drawers-files-lightbox.css,05-notebook-sidecard.css,09-automation-v3.css}}`, `internal/calico/{okr.go,notebook.go,memapi.go,memory.go,cli.go,dream.go,notes_okr_plan_test.go,drawer_widen_layout_polish_test.go,worker_drawer_close_anim_test.go}`, `docs/demo/`)**:
  - Redesigned the Automation Memory tab into a frameless pure-paper 4-section stream (`okr.md` goals, active tasks + lazy archive fold, unwrapped standing rules, notes & tidy logs, read-only `messages.md` footnote) with a desktop 1px split reader/editor and mobile native `<dialog>` bottom sheet.
  - Added optional `memory/okr.md` (and `okr-done.md`) support with a 1px hairline "Plans" (`规划中`) sub-section under the Notebook Active tab and frameless objective grouping on "Show all".
  - Upgraded wide-desktop right drawers (`Thread` / `Worker` / `File`) to a strict 50:50 widened split with smooth GPU FLIP expand/shrink glides, centered worker startup brief with clean breathing room, and restored smooth GPU close transitions across desktop, iPad, and mobile (including auto-close when live workers finish).
- **Multi-Source Local Plugin Batch Updates (`calico plugin update --all`) (`internal/calico/{local_plugins.go,local_plugins_api.go,cli_plugin.go,cli_plugin_test.go,local_plugins_test.go}`)**:
  - Tracked multi-source installation provenance (`source`, `source_type`, `repo_url`, `ref`, `commit`, `subpath`, `manifest_sha256`), added `POST /api/super/plugins/update` for two-step batch preview/apply with per-plugin failure isolation, and added `calico plugin update --all [--check] [--yes] [--no-restart] [--json]` plus single-plugin `--source` / `--ref` overrides.
- **Original Oversized Video Downloads (#13 by @yingxu95827) (`internal/calico/{files.go,files_test.go,unified_attachment_cards_test.go}`, `web/{js/14-files-lightbox.js,i18n.js}`, `docs/demo/`)**:
  - Allowed direct original downloads of regular video files exceeding the 100 MB inline preview limit on local hubs (`GET /api/file?download=1`), returned `X-File-Size`, `X-File-Path`, and `X-Calico-Resolved-Path` on `413` video preview limits, and guided cross-hub viewers to download from the hosting Hub while safeguarding cross-hub downloads from oversized Blob buffering.
- **macOS TCC Prompt Elimination, Router Transient Cancel Fast Retry & Worker Full Transcript Drainage (`internal/calico/{tcc_guard.go,tcc_guard_test.go,desktop.go,external.go,agy.go,chat.go,super_router.go,super.go,super_loop.go,superapi.go,router_retry_test.go,agy_transcript_truncation_test.go}`)**:
  - Eliminated repeated macOS TCC app-data permission dialogs via a silent non-prompting Full Disk Access gate for `~/Library` background scans (with `CALICO_CLAUDE_DESKTOP=1/0` override) and a process-level `permDeniedGuard` permission circuit breaker.
  - Added silent fast retries (`[2s, 5s]`) for transient Router cancellation/timeout errors with live `retrying` micro-status and concise human-facing failure notices when retries exhaust.
  - Hardened Antigravity full-transcript reads and drained post-report worker replies cleanly before `calico stop`.

### Client / API Changes

- **Batch Local Plugin Updates & Multi-Source Provenance (`POST /api/super/plugins/update`, new/additive, backward compatible)**:
  - Added `POST /api/super/plugins/update` accepting `{dry_run?, preview_token?, selected_ids?, no_restart?}` and returning `LocalPluginBatchUpdateResponse` (`dry_run`, `preview_token`, `requires_confirmation`, `items[]`, `errors[]`, `summary`).
  - `POST /api/super/plugins/{id}/update` accepts optional `source`, `ref`, and `no_restart` fields; response adds optional `previous_commit`, `current_commit`, `latest_commit`, `source`, `source_type`, `ref`, and `restarted`.
  - `LocalPluginView` (`GET /api/super/plugins`) adds optional `source_type`, `source_ref`, `source_commit`, `source_subpath`, and `source_repo_url`.
  - CLI adds `calico plugin update --all [--check] [--yes] [--no-restart] [--json]` and `calico plugin update <id> [--source SRC] [--ref REF] [--no-restart]`.
- **Notebook & Memory OKR Plans (`GET /api/super/notebook`, `GET /api/super/memory`, additive, backward compatible)**:
  - `GET /api/super/notebook` adds optional `plans` (`[]notebookPlan`) and `okr` (`exists`, `path`, `file_path`, `done_exists`, `done_path`, `done_file_path`, `updated_at`, `title`, `summary`, `objectives`, `counts`).
  - `GET /api/super/memory` adds optional `okr` summary metadata and includes `okr.md` full text inline in `?summary=1` mode (`okr-done.md` remains `summary_only: true`).
- **Oversized Video Downloads & File Headers (`GET/HEAD /api/file`, additive, backward compatible)**:
  - Regular video files larger than 100 MB now download cleanly via `GET /api/file?download=1`; `413` responses for oversized inline video previews include `X-File-Size`, `X-File-Path`, and `X-Calico-Resolved-Path`.
- **Router Retry Activity, Worker Stop `force`, & External Source Preservation (additive, backward compatible)**:
  - Router status in `GET /api/super` and SSE `super` snapshots adds `activity: "retrying"` while silently retrying transient Router cancellations.
  - `POST /api/super/stop` accepts optional `force` (`bool`, `omitempty`) to bypass post-report reply draining.
  - `POST /api/super/say` preserves sanitized external `source_channel` values (rejecting local/web markers) to exempt external-origin replies from Web-active notification suppression.
- **Breaking changes**: None (all new routes, headers, CLI flags, and optional JSON fields are strictly additive and backward compatible; `/app.js` and `/app.css` continue to be served identically from `web.FS`).

---

## v0.3.34 (2026-12-03)

### Highlights

- **5-Tab Automation Redesign, `calico plugin` CLI, Manifest v2 & Authenticated `web_url` Reverse Proxy (`internal/calico/{local_plugins.go,local_plugins_api.go,local_plugin_proxy.go,cli_plugin.go,memapi.go,auto_5tabs_v3_test.go,cli_plugin_test.go,local_plugin_proxy_test.go,local_plugins_test.go,memory_card_header_test.go,modal_tab_jitter_test.go}`, `web/{index.html,app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Unified all 5 Automation tabs (Memory, Timers, Inbox, Integrations, Settings) onto a centered 792px layout with primary canvas surfaces, 1px hairline borders, borderless 3-tier button grammar, soft-trough segmented controls, content-sized dropdowns, deduplicated sidebar automation error badges, Markdown H1/H2 title extraction for memory/note cards, mobile card header grid polish, and zero-jitter modal tab/state switching.
  - Added full `calico plugin` CLI (`ls`, `info`, `add`/`install`, `start`, `stop`, `restart`, `enable`, `disable`, `logs`, `update`, `remove`, `doctor`, `validate`), Manifest v2 compatibility (`schema_version`, `min_calico_version`, `requires`, `permissions`, `doctor_cmd`, `platforms`, `keywords`, metadata), environment isolation, upgrade command/permission/URL diffs, and `GET /api/super/plugins/doctor`.
  - Added optional validated `web_url` support on local plugins (hidden when stopped or disabled) with an authenticated Hub reverse proxy (`/plugins/{id}/`) for loopback plugin web UIs featuring CSRF/origin enforcement.
- **Router Quota Auto-Fallback, One-Click Recovery & Pals Topic Timeline (`internal/calico/{router_fallback.go,engine_switch.go,super.go,superapi.go,store.go,peer.go,peer_api.go,peer_pull.go,router_quota_fallback_test.go,pals_chat_history_test.go}`, `web/{app.js,app.css,quota.js,quota.css,i18n.js}`, `docs/demo/`)**:
  - Added instant deterministic quota-exhaustion detection for the main Router with automatic fallback switching (`router_fallback_kind` / `router_fallback_model`), ranked switch candidates (`switch_options`), and one-click recovery or primary-engine restoration (`POST /api/super/router/recover`).
  - Upgraded Calico's Pals correspondence history to a topic-grouped 1px timeline styled natively like Calico chat, with paginated history (`before`, `entry_id`, `topic_id`), cleaned human-readable titles/bodies, and direct gray-bar jumping from main chat.
- **Worker Drawer Polish: Frameless Startup, 100ms Bridge Streaming, Symmetric Command Collapse & Soft-Wrap, Auto-Fold CoT & Zero-Jump History (`internal/calico/{chat.go,acp_bridge.go,bridge_common.go,worker_startup_ux_test.go,worker_earlier_anim_test.go,worker_drawer_scroll_test.go,worker_drawer_polish_test.go,worker_fold_done_cot_test.go,worker_todo_click_test.go,bridge_stream_100ms_test.go,wd_brief_jump_test.go,wd_cmd_collapse_wrap_test.go,ios_wd_fluid_load_test.go,ipad_worker_drawer_anim_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Softened worker startup blank states with a frameless auto-expanded Task Brief aligned to the 1px execution rail (live `--vh` dynamic viewport height) and smooth zero-jump breathing loader & prepend animations for earlier messages (`loadEarlier`).
  - Accelerated ACP/RPC bridge streaming to 100ms dual-cadence with scoped hydration; unified completed worker turns into a single auto-folded collapsible CoT row while keeping waiting turns live until idle (`waiting -> idle`).
  - Added symmetric expand/collapse grid animations (`0fr <-> 1fr`) on expanded command/tool details with default soft-wrap across command headers, outputs, unified diffs, and read-group paths; preserved tail-truncated todo plans (`plan`), stabilized scroll anchoring and bottom pinning, eliminated Task Brief / summary / iOS / iPad load jumps with pure-GPU fluid reveals, and fixed desktop sidebar expand end-jolt.
- **Main Chat Ink Feather Reveal, Mid-Stream Option FLIP, 5 Waiting Micro-Status Copies, Wrapping `--opt` Buttons, Downvote & Topic Dots (`internal/calico/{super.go,superapi.go,store.go,smart_pending.go,chat_motion_test.go,downvote_test.go,main_chat_jitter_test.go,rich_reveal_anim_test.go,router_activity_test.go,topic_unread_dot_test.go,smart_pending_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Landed Ink Feather reveal v2, inner list markers, tall-reply smart scroll, mid-stream `--opt` FLIP transitions, 5 refreshed waiting micro-status copies, natural line wrapping for long `--opt` buttons, clean plain-text formatting for Markdown tables/metrics/steps in Copy & Open, and pure-GPU skeleton/reveal animations for rich visuals and main earlier loads.
  - Added lightweight message downvote (`POST /api/chat/downvote`) and add-note correction flow.
  - Separated true pending decision/todo amber dots from passive unread dots in Sidebar Threads, widened the 24h active topic window, relaxed same-topic recede behavior, and eliminated working-row bounce, sidebar/chrome jumps, and async rich-card scroll drift.
- **Mobile Pull-from-Top Dismissal Across All 12 Drawers/Sheets, iPad 60 FPS & Performance Convergence (`internal/calico/{mobile_sheet_pull_dismiss_test.go,ipad_worker_drawer_anim_test.go,sidebar_expand_glide_test.go,chat_render_perf_test.go}`, `web/{app.js,app.css}`, `docs/demo/`)**:
  - Unified mobile pull-from-top dismissal across all 12 drawers and sheets, clearing the mobile return stack cleanly on pull-to-dismiss.
  - Resolved WebUI performance regressions across desktop, iPad, and mobile (WebKit-friendly font weights, rAF-coalesced layout reads, reduced forced layouts, and 60 FPS iPad drawer/scroll animations).
- **ACP/RPC Bridge Prompt Delivery, Worker Liveness, Router Guidance & Feishu Enhancements (`internal/calico/{acp_bridge.go,pi_rpc_bridge.go,bridge_common.go,worker_liveness.go,worker_error.go,fleet.go,super.go,feishu_ws.go,lark.go,cli.go,memory.go,dream.go,bridge_prompt_delivery_test.go,worker_liveness_p0_test.go,feishu_card_topic_test.go,feishu_ws_test.go,route_a_collab_test.go}`, `docs/index.html`, `README.md`, `README.zh-CN.md`)**:
  - Restored bracketed-paste prompt delivery and hardened startup ordering for ACP/RPC bridge agents, eliminating empty-prompt startup failures.
  - Hardened worker liveness guards, `agent_name_taken` candidate resolution, and failed-spawn workspace reclamation; refined `ROUTER.md` turn-pacing, positive `--opt`, and milestone advisor guidance, and refreshed the website/README tagline.
  - Added automatic `@` mention of the original sender in Feishu feedback group replies (`--no-mention` / `no_mention` opt-out, safe fallback on missing/unsafe IDs, and tag-breakout sanitization), topic subtitles in Feishu interactive card headers, and recent group/thread context attachment on inbound group messages.

### Client / API Changes

- **Local Plugin Authenticated Reverse Proxy, Doctor Endpoint, Manifest v2 & CLI (new/additive, backward compatible)**:
  - Added authenticated Hub reverse proxy routes `GET/POST/PUT/PATCH/DELETE/OPTIONS /plugins/{id}` (redirects to `/plugins/{id}/`) and `/plugins/{id}/` for enabled local plugins declaring a validated loopback `web_url`.
  - Added `GET /api/super/plugins/doctor` (optional `?id=<plugin_id>`) returning `LocalPluginDoctorResponse` (`calico_version`, `os`, `reports[]`, `errors[]`, `healthy`).
  - Extended `plugin.json` manifests and `/api/super/plugins` views with optional Manifest v2 fields: `schema_version`, `min_calico_version`, `author`, `license`, `repository`, `web_url`, `web_proxy_url` (view-only), `keywords`, `requires` (`os`, `bins`, `min_versions`), `permissions` (`access`, `hub_scopes`, `network`, `write_confirmation`), `doctor_cmd`, `platforms`, `compat`, and upgrade `diff` (`has_changes`, `requires_confirmation`, `changes[]`).
  - Added `calico plugin` CLI (`ls|list`, `info`, `add|install`, `start`, `stop`, `restart`, `enable`, `disable`, `logs`, `update [--check] [--yes]`, `remove|rm|uninstall [--purge]`, `doctor`, `validate [--strict]`).
- **Router Quota Auto-Fallback & One-Click Recovery (new/additive, backward compatible)**:
  - Added `POST /api/super/router/recover` accepting `{entry_id?, option_index?, restore_primary?}` to apply a ranked switch option or restore the primary router engine (`202 Accepted` on primary restore).
  - `Settings` (`GET/POST /api/super/settings`) adds optional `router_fallback_kind` and `router_fallback_model`; `POST /api/super/settings` accepts optional `clear_fallback` (`bool`).
  - Router status in `GET /api/super` and SSE `super` snapshots adds optional `activity`, `fallback_active`, `primary_kind`, and `primary_model`.
  - `Entry` adds optional `switch_options` (`[]RouterSwitchOption`: `label`, `kind`, `model`, `effort`) and event `tone: "quota-switch"`.
- **Message Downvote API (new/additive, backward compatible)**:
  - Added `POST /api/chat/downvote` accepting `{entry_id|id, downvoted?}` and returning `{ok, entry_id, downvoted, claps, changed}`; `Entry` adds optional `downvoted` (`bool`, `omitempty`).
- **Pals Paginated Topic Timeline (`GET /api/super/peers/{id}/messages`, additive, backward compatible)**:
  - Added optional query parameters `before`, `entry_id`, and `topic_id`; response adds `peer`, `total`, `has_more`, `next_before`, and `anchor_msg_id` alongside `messages[]`; `PeerMessage` adds optional cleaned `title` and `body` fields.
- **Worker Tail-Truncated Plan, Memory Titles & Feishu Feedback Reply Auto-Mention (additive, backward compatible)**:
  - `GET /api/panes/{id}/messages` adds optional `plan` (`*Message`, `omitempty`) carrying the latest plan/todo tool message even when older than the tail window.
  - Memory file responses (`GET /api/super/memory`, `GET /api/super/memory/done`, `GET /api/super/memory/file`) add optional `title` (`string`, `omitempty`, extracted from leading Markdown H1/H2).
  - `POST /api/super/feishu/reply` accepts optional `no_mention` (`bool`, default `false`, auto-mentioning the original sender in feedback group replies when known); CLI adds `calico feishu reply --no-mention`.
- **Breaking changes**: None (all new routes, query parameters, optional JSON fields, Manifest v2 fields, and CLI flags are strictly additive and backward compatible).

---

## v0.3.33 (2026-12-02)

### Highlights

- **Worker Drawer Immersion, Portrait Stability, Zero-Flash Boot & Borderless Task Brief (`web/{app.js,app.css,i18n.js}`, `internal/calico/{chat.go,acp_bridge.go,drawer_portrait_twitch_test.go,drawer_widen_polish_test.go,worker_load_transition_test.go,worker_timeline_backend_test.go,worker_timeline_ui_test.go}`, `docs/demo/`)**:
  - Eliminated desktop portrait worker drawer twitch, async backfill teleport jumps, Frame-0 header kicks, and forced pre-stage reflows by scaling initial tail windows to viewport height (`fillViewportTail`), scoping narrow-container rules, hoisting drawer staging variables before layout toggles, keeping open opacity solid, and holding the 240ms glide lock cleanly.
  - Eliminated transient xterm terminal flashes and plain-shell card leaks when opening booting or remote workers (keeping agent panes in structured chat mode, resetting `#wd-screen` before reveal, preserving last known agent kind across transient RPC errors), paired with smooth cold-load cross-dissolve reveals.
  - Restored borderless paper-stream styling for the collapsed `Task brief` row coaxially aligned with the 1px execution rail, rendered interim assistant narration directly on the paper stream, surfaced concrete running commands / cwd-relative short filenames on the live 1-line header, merged the floating execution plan overlay into the bottom dock, deduplicated top header summaries, refined wide-drawer sizing (~54% viewport) and `:focus-visible` rings, added unique ACP thought `step_id`s with bounded `truncated` CoT bodies, and rendered Claude Code auto-compact summaries (`kind: "compaction"`) as light centered collapsed dividers.
- **Refresh Unread Anchor Preservation, Zero-Jitter Inline Replies & Attachment Stability (`web/{app.js,app.css}`, `internal/calico/{refresh_unread_anchor_test.go,inline_jitter_and_attachment_flash_test.go,chat_render_perf_test.go}`, `docs/demo/`)**:
  - Preserved the exact first unread message position across refreshes and live SSE cache reconciliation by extending the programmatic-scroll guard past `finishSuperTopics()`, binary-searching unread viewport scans, guarding `clientHeight <= 0` first paints with `ResizeObserver` re-anchoring, and handling truncated snapshots (`>45` entries), slow-network unread growth, and cross-device read clears.
  - Eliminated inline reply width jitter, multiline scroll bounces, attachment gallery / HTML card flashes, and option pill clipping via fixed `min(340px, 100%)` inline composer sizing, offscreen mirror autosizing, screen-coordinate pinning across SSE updates, hydration-invariant `entryArtifactsSig()` in-place patching, `999px` rounded option pills, and image paste support in interjection and inline replies.
- **Topic Unread Dots, Concise Topic Summaries, Inbox Labels & Quiet Sidebar Automation (`web/{app.js,app.css,i18n.js,index.html}`, `internal/calico/{super.go,superapi.go,store.go,memory.go,cli.go,topic_unread_dot_test.go,reply_thread_test.go,inbox_source_labels_test.go,auto_nav_queue_contract_test.go,topic_aggregation_test.go}`, `docs/demo/`)**:
  - Added minimalist topic unread dots and a collapsed notebook indicator, surfaced cleaned latest summaries with slim metadata in the topic list, defaulted the notebook to Topics, added frameless cross-day dividers and clickable worker report banners in main chat, and propagated worker topics plus 24-hour active topics into `memory/messages.md` and `SearchHit.topic`.
  - Humanized inbox event source and thread labels (resolving `peer_names`) and guarded automatic external-source quoting and unquoted topic backbinding against multi-turn / mixed-batch races.
  - Quieted the sidebar Automation navigation row when healthy (keeping connection and timer counts in hover tooltips while reserving inline sub-text for errors, pending pal requests, and queued messages), achieved 60fps zero-rebound sidebar collapse, unified iPad / tablet overlay right drawers, split Launch into Agent / Terminal tabs hiding uninstalled agents, and hardened iOS 26 / iOS Chrome (`CriOS`) keyboard insets with named SSE `event: ping` zombie-stream recovery.
- **Live Top-Bar Model Picker Sync, Slim Pals Modal & Copy Cleanup, Custom CSS Hook & MIT License (`web/{app.js,app.css,i18n.js,index.html}`, `internal/calico/{custom_css.go,peer.go,peer_api.go,memory_io.go,model_picker_sync_test.go,pals_modal_slim_test.go,custom_css_test.go}`, `LICENSE`, `README.md`, `README.zh-CN.md`, `scripts/demo.sh`, `docs/demo/`)**:
  - Kept the top-bar model picker synchronized in real time with external `router_model` changes and Settings saves via sequence-deduplicated `/api/super/settings` refreshes and live SSE drift detection while preserving explicit default-model selections and pending-restart picks.
  - Streamlined the Calico's Pals modal with a clean editorial layout, steady GPU tab motion, zero-ghost popover teardown, auto-degraded `revoked_by_peer` handling with one-click copy-invite repair, Pals pairing backup/restore inside memory archives (`peers.json`), and cleaner pal timeline copy with raw `(#topic)` slugs and `Nms` latency suffixes removed.
  - Added the lightweight zero-restart `~/.calico/custom.css` theme hook (`GET /custom.css`, 1 MiB cap, `Cache-Control: no-store`, stripped from offline `docs/demo/`) and added the **MIT `LICENSE`** with license notes in `README.md` and `README.zh-CN.md`.
- **Silent Dream, Worker Error Convergence, Lifecycle Hardening, Multi-Port Auth & Auto-Created `worker_cwd` (`internal/calico/{dream.go,worker_error.go,super.go,superapi.go,fleet.go,herdr.go,hub.go,local_ui.go,server.go,external.go,feishu_ws.go,node.go,cli.go}`, `docs/install.sh`)**:
  - Kept offline Dream sessions strictly silent (blocking `POST /api/super/reply` with `409 Conflict` while dreaming, deduplicating `instructions.md` against `ROUTER.md`/skills, and keeping one standing rule per concise bullet), skipped false `.plist` linkification, and auto-created missing `worker_cwd` directories (locally and via `POST /api/node/ensure-dir`, falling back safely to `~` with a notice on creation failure).
  - Eliminated tool-output error false positives and raw `chat:main` error card noise, silenced routine bypass-mode worker approval prompts for a 28s router-first grace window, hardened worker lifecycle tracking (`Super.tick` causality guard, 3-tick miss debounce, typed `herdr` RPC raw-field-map unmarshaling, `herdr >= 0.9` Codex `interactive_ready` gating, and `choice: "esc"` submenu escape), filtered Calico-owned sessions out of External "Recent" lists, reduced Feishu WS reconnect noise, and added Hub-scoped multi-port cookies (`calico_token_<hash>`), `X-Calico-Auth: required` 401 distinction, loopback `localUIProxy` silent cookie restore, and offline upload fallback to Hub.

### Client / API Changes

- **Custom User Stylesheet Hook (`GET /custom.css`, new, unauthenticated static route, additive)**:
  - Serves optional `<dataDir>/custom.css` (default `~/.calico/custom.css`, honoring `CALICO_HOME` / custom data directory) with `Content-Type: text/css; charset=utf-8` and `Cache-Control: no-store`. Returns `200 OK` with an empty body when absent, reloads edits on refresh without restarting the Hub, and returns `413 Request Entity Too Large` if larger than `1 MiB`.
- **Hub-Scoped Multi-Port Session Cookies, Auth Headers & Local UI Restore (additive, backward compatible)**:
  - Session cookies now use a hub-instance-scoped name `calico_token_<8-hex-hash>` so multiple hubs on different ports of the same host never overwrite each other; legacy unscoped `calico_token` cookies remain accepted for smooth upgrades and are only cleared on logout when belonging to the same hub.
  - `POST /api/node/local-session` adds optional `cookie_name` (`string`) to its JSON response; `401 Unauthorized` responses from `Server.auth` include header `X-Calico-Auth: required`; `localUIProxy` adds loopback-only `POST /api/local-ui/restore` for silent cookie recovery.
  - Upstream `401` errors from remote peers on `/api/super/peers/{pair,approve,send}` are mapped to HTTP `502 Bad Gateway` so revoked peer links never trigger local Hub session logout.
- **Named SSE Keepalive Heartbeat (`GET /api/events`, `GET /api/super/events`, `GET /api/panes/{id}/messages`, backward compatible)**:
  - SSE keepalive frames now emit `event: ping` with `data: {}` (replacing `: ping` comment lines) so browser/mobile `EventSource` clients can monitor liveness and recover from silent zombie connections.
- **Worker Conversation `Message` Schema (`GET /api/panes/{id}/messages`, SSE `msgs`, additive)**:
  - Added message kind `kind: "compaction"` for Claude Code auto-compact continuation summaries (`isCompactSummary: true`).
  - Added optional boolean field `Message.truncated` (`omitempty`) indicating a `thought` body was clipped at the server cap.
- **Super Snapshot, State, Triggers, Search, Devices, Spawn & Offline Errors (additive, backward compatible)**:
  - `GET /api/super` and SSE `super` snapshots add optional `paired_browsers` (`int`, `omitempty`) and `notify_configured` (`bool`, `omitempty`).
  - `AgentView` (`GET /api/state`, SSE `state`) adds optional `ask_silenced` (`bool`, `omitempty`) during the routine bypass-mode router-first grace window.
  - `Trigger` (`GET /api/super/triggers`) adds optional `topic` (`string`, `omitempty`), and the triggers response adds optional `peer_names` (`map[string]string`, `omitempty`).
  - `SearchHit` (`GET /api/super/search`) adds optional `topic` (`string`, `omitempty`).
  - `GET /api/devices` adds optional `herdr_version` on online machine entries plus `herdr_version` and `min_herdr_version` under `hub`; `calico node` sends `X-Calico-Herdr-Version` on connect.
  - `POST /api/super/spawn` adds `cwd` and optional `cwd_fallback` (`string`, `omitempty`) to its response; node tunnel adds internal `POST /api/node/ensure-dir`.
  - `POST /api/super/reply` returns `409 Conflict` while an offline silent Dream session is active; `POST /api/super/answer` allows `choice: "esc"` even when `screenAsks()` is false.
  - Hub-to-node `503` offline forwarding errors add structured `code: "machine_offline"` and `machine` fields alongside `error`.
- **Pals Revoked State & Memory Archive Bundling (additive, backward compatible)**:
  - `PeersSummary` adds optional `revoked` (`int`, `omitempty`); `PeerPingResult` adds optional `status` (`"revoked_by_peer"`) and `degraded` (`bool`, `omitempty`).
  - Memory export/import archives (`GET /api/super/memory/export`, `POST /api/super/memory/import`) optionally bundle and restore Pals pairing configuration (`peers.json`), and the import response adds optional `peers_imported` (`int`, `omitempty`).
- **Breaking changes**: None (all new routes, headers, SSE `ping` events, JSON fields, and status mappings are strictly additive and backward compatible).

---

## v0.3.32 (2026-12-02)

### Highlights

- **Worker Drawer 3-Layer Conversation Flow, 1px Vertical Execution Timeline & Cross-Engine CoT (`internal/calico/{chat.go,acp_bridge.go,bridge_common.go,chat_test.go,cursor_bridge_test.go,chat_render_perf_test.go,worker_timeline_backend_test.go,worker_timeline_ui_test.go}`, `web/{app.js,app.css,i18n.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Redesigned the Worker conversation drawer into a structured 3-layer reading flow per turn: **L1** user task/prompt bubbles and final assistant replies (with file-change summary footer), **L2** a 1px vertical execution rail grouping intermediate reasoning (`thought`), tool calls, and interim assistant notes (`phase: "interim"`) — folding settled turns into a single summary pill (`Thought & ran N steps · duration`), showing live active steps with a subtle breathing dot and streaming whisper line while collapsing earlier steps on demand, and **L3** expandable step detail panels (CoT prose, syntax-colored unified diffs with `+added / -removed` counts, and bounded tool I/O) with stable `step_id` disclosure keys and `userPinned` toggle persistence across live SSE updates.
  - Added cross-engine Chain-of-Thought (CoT), timing, tool categorization, and unified diff extraction across **Antigravity** (`PLANNER_RESPONSE.thinking` / `thought`, tool `Created At`/`Completed At` durations, and `edit_file` diffs), **Claude Code** (`thinking` content blocks, `Edit` diffs, and durations), **Codex** (`reasoning` summaries, `apply_patch` unified diffs, and durations), and **ACP bridges** (persisting streaming `agent_thought_chunk` updates as `thought_chunk` entries and extracting `type: "diff"` tool blocks while honoring `skipReplayLog` and strictly isolating CoT from PTY stdout, `GET /api/panes/{id}/last`, and Router context).
  - Kept drawer rendering fast and accessible with `contain: layout style` turn isolation, GPU compositor-only animations (`@keyframes tl-breathe`, `@keyframes tl-reveal`) that auto-pause when backgrounded or while sheets open, zero `:has()` or height transitions on timeline disclosures, complete bilingual (`tl.*`) copy, and synchronized `docs/demo/` showcase data.
- **Persistent `calico stop` State & False Recovery Alert Suppression (`internal/calico/{store.go,super.go,superapi.go,worker_gc.go,stop_worker_test.go}`)**:
  - Persisted `Worker.Stopped` (`stopped: true`, no SQLite schema migration) immediately on `POST /api/super/stop` / `calico stop` before any sleep or `herdr` RPC, marking the worker `ended: true` and `status: "gone"`, clearing `pane_id` / `workspace_id` / `startup_failed` / `idle_since`, canceling retry/no-agent/background timers, unsubscribing threads, and marking single-target queued triggers as `ignored`.
  - Prevented `Super.tick`, `workerDead`, `workerSettled`, `SpawnWithTopic`, and `isStartupEmptyShell` from resurrecting explicitly stopped workers (including previously `failed`, `done`, or `waiting` workers whose bare shell pane lingers or reappears across `herdr`/Hub restarts) or firing false `is back` / `isn't running in its pane` recovery alerts, while preserving pane-restore recovery for unstopped workers and keeping repeated `calico stop` calls idempotent with no duplicate stop events.

### Client / API Changes

- **Worker Conversation `Message` Schema (`GET /api/panes/{id}/messages`, SSE `msgs` patches, additive, backward compatible)**:
  - Added message kind `kind: "thought"` alongside `user | assistant | tool | ask`. Clients that do not yet render reasoning steps may safely skip `kind === "thought"`; `GET /api/panes/{id}/last` continues returning only `kind === "assistant"` text and never leaks `thought` entries.
  - Added optional additive fields on `Message` (all `omitempty`):
    - `phase` (`"interim"` for mid-turn assistant commentary followed by tool calls; omitted / `"final"` for final replies)
    - `turn_id` (turn grouping key advancing on each user message)
    - `step_id` (stable step disclosure identifier across streaming updates)
    - `category` (`"read" | "search" | "edit" | "command" | "subagent" | "web"`)
    - `status` (`"running" | "done" | "error"`)
    - `summary` (concise first-line thought summary or tool target)
    - `diff` (optional unified diff for edit tools) and `diff_stat` (`{"added": int, "removed": int}`)
    - `started_at` (Unix timestamp in milliseconds) and `duration_ms` (elapsed milliseconds)
  - Internal ACP bridge JSONL transcripts (`acpLogEntry`) add `type: "thought_chunk"` and optional `diff` (`omitempty`).
- **Worker `stopped` Field & Idempotent Stop Semantics (`GET /api/super`, SSE `super` snapshots, `POST /api/super/stop`, additive, backward compatible)**:
  - `Worker` JSON payloads add optional boolean field `stopped` (`omitempty`, `true` after explicit `calico stop` / `POST /api/super/stop` and persisted across Hub restarts).
  - `POST /api/super/stop` immediately sets `stopped: true, ended: true, status: "gone"` with empty `pane_id` / `workspace_id`, suppresses subsequent `herdr` recovery/failure alerts, and is idempotent on repeated calls (`200 {"ok": true}` without duplicating stop timeline events).
- **Breaking changes**: None (all new `Message` kinds/fields, `Worker.stopped`, and ACP log fields are strictly additive and backward compatible).

---

## v0.3.31 (2026-12-02)

### Highlights

- **Router Topic Tagging, 3-Tier Unclosed Topic Pinning & Cross-Topic Pending Safety (`internal/calico/{cli.go,db.go,dup_opts.go,integration.go,memory.go,smart_pending.go,store.go,super.go,superapi.go,router_topic_test.go,unclosed_topic_cue_test.go}`, `web/{app.js,app.css,cache.js,i18n.js}`, `docs/demo/`)**:
  - Added lightweight model-driven topic tagging (`--topic "short title"` on `calico reply` and `calico spawn`, persisted as optional single-line `<= 64`-rune `topic` on `Entry` and `Worker` with zero new SQLite tables): auto-backbinds untagged originating messages via copy-on-write, inherits/preserves `Worker.Topic` across `spawn --resume`, logs `[topic: ...]` in `memory/messages.md` across router rotations, and upgrades `computeReplyThreads` to merge unquoted follow-ups and linked workers chronologically in place without full drawer rebuilds while preserving full fallback for untagged chains.
  - Added 3-tier pinning and restrained status cues in Sidebar Threads: Tier 0 (unclosed `--opt` / `--check` pending, DESC activity) > Tier 1 (active running workers, DESC) > Tier 2 (settled history), scanning all thread entries for pending cues (`Needs decision` / `待拍板` vs `To do` / `待处理`) and rebuilding cues cleanly on live language switches.
  - Prioritized topic titles (`<topic> · Needs decision / To do`) in both collapsed `#pending-bar` and expanded `#pending-list`, and hardened `smart_pending` / `dup_opts` across backend and frontend optimistic checks so unquoted or cross-topic messages never prematurely dismiss or supersede another topic's open `--opt` / `--check` cards.
- **Rich Visuals: Outside Code/Diff Micro-Slot, Grayscale Mermaid Theme & Safe Adaptive Pure-CSS Animated SVG (`web/{app.js,app.css,i18n.js}`, `internal/calico/{cli.go,rich_visuals_test.go,chat_render_perf_test.go,mobile_expand_anim_fps_test.go}`, `docs/demo/`)**:
  - Moved code language tags, Diff stats, and frameless copy micro-buttons into an outside top-right `.md-code-bar` slot above `.md-code-surface` (zero code overlap, symmetric padding, warm light `#f6f6f5` / deep graphite `#161619` surfaces, default soft-wrap), and converged Diff `@@` hunks and headers to neutral grays with 2px full-height semantic left rails and hanging `+/-` indents.
  - Refined Border Calico Light and Linear Deep Graphite Dark three-tier grayscale Mermaid themes with dashed subgraphs and low-specificity `:where()` defaults so author `classDef` status nodes remain intact.
  - Exposed all 15 `--calico-*` semantic theme variables on `:root` (inlined on SVG export), hardened SVG sanitization with a strict SVG-namespace element/attribute allowlist (blocking `<script>`/`<foreignObject>`/`<image>`/`<feImage>`/`on*`/external URLs, stripping CSS comments and decoding hex escapes before scoping `[data-svg-scope]`, IDs, compositor-only `@keyframes`, and safe SMIL subsets), added accessible pause/play micro-buttons with 360px offscreen `IntersectionObserver` auto-pause and `prefers-reduced-motion` freeze, and centered non-scrollable inline SVGs (`.rv-svg-stage`) to scale responsively across reading columns with portrait height capped at `min(68dvh, 560px)`.
- **Subscription Quota Resilience, Generic Plugin Quota Protocol, Freshness UI & Multi-Machine Aggregation (`internal/calico/{quota.go,local_plugins.go,hub.go,quota_test.go}`, `web/{quota.js,quota.css,app.js,i18n.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Relaxed CLI quota collection timeouts (`agy` 40s, `codex` 35s, full/worker refresh `>= 65s`), classified SIGKILL deadline expirations accurately as timeouts with 1 short retry and structured per-agent collection metrics, and preserved cached data instead of clobbering fresh snapshots on transient probe errors.
  - Extended the generic local plugin `status_cmd` JSON contract with an optional `quota` payload so enabled local plugins can report subscription/gateway quota pools and windows directly into `/api/quota` (`source: "plugin"`), pinning top-level alerts when any active window reaches `remaining_pct <= 0` or `over == true`.
  - Surfaced per-agent `updated_at` timestamps and restrained stale badges (`>= 10m` or timeout-preserved cache) in the quota popover, eliminated cross-engine silent fallback in the quota ring/menu (explicitly showing untracked/unavailable state and labeling engine names in global views), and added Hub multi-machine quota aggregation (`GET /api/quota?machine=all`, `POST /api/quota/refresh?machine=all`) grouped per online machine while preserving remote machine groups across local SSE pushes.
- **Calm Router Signals, Human-First Event Queue & Concise `ROUTER.md` (`internal/calico/{background.go,super.go,worker_error.go,cli.go,calm_router_signal_test.go,dream_test.go}`)**:
  - Expanded terminal status-footer detection for running background tasks, shells, terminals, subagents, and timers (skipping box borders and prose above the prompt), transitioning workers with active background work into `waiting` without noisy mid-turn `finished a turn` router wakes while periodically re-checking so silent background completions, reports, `BLOCKED` dialogs, API errors, and exits are never missed.
  - Prioritized human `chat:main` messages ahead of urgent worker/system events and low-priority background pings before the 20-event batch cap (deferring fresh low-priority pings when human chat is queued, with a 3-minute anti-starvation ceiling) and delivered human router turns ahead of worker RPCs.
  - Tightened `ROUTER.md` guidance so `--opt` focuses on decisions and worthwhile one-tap next steps while low-risk in-scope steps run directly, paired waiting tasks with follow-up timers, and encouraged concise Mermaid / adaptive pure-CSS SVG visuals over bullet walls within existing byte budgets.
- **Copy-Open & `--check` Single-Row Ergonomics, Managed Plugin Deduplication & Reachable Webhook URL (`internal/calico/{local_plugins.go,agent_plugin.go,gitforge_cli.go,superapi.go,source_badge_test.go,local_plugins_test.go,hook_base_url_test.go}`, `web/{app.js,app.css}`, `docs/demo/`)**:
  - Unified unfinished pure `--check` todos that also have a copy-open target into a single-row `.reply-opts.reply-check-co` layout (monochrome primary copy-open capsule + borderless inline `Mark as done`), silently auto-dismissing the pure `--check` todo on copy-open click with zero row rebuilds or vertical shift, and normalized trailing `— Calico` signatures onto their own double-newline paragraph.
  - Canonicalized `provider_file` / `agent_file` paths in local plugin manifests before emitting `duplicate_warning` so plugins explicitly managing legacy `~/.calico/{providers,agents}/*.json` files do not trigger false warnings while preserving warnings for unmanaged duplicates.
  - Preferred the hub's non-loopback reachable HTTP(S) base URL (`hook_base_url`) for local script `/hooks/ci` endpoints and `Copy AI prompt` when viewing the Web UI through a local loopback reverse proxy.

### Client / API Changes

- **Generic Local Plugin `quota` Protocol (new, additive, backward compatible)**:
  - Local plugin `status_cmd` stdout JSON now supports an optional `quota` object (`kind`, `name`, `status`, `plan`, `note`, `link_text`, `link_url`, `updated_at`, `pools`, `windows` with `id`, `label`, `model`, `models`, `remaining_pct`, `reset_at` / `resets_at`, `enforcing`, `over`). Enabled plugins emitting `quota` are automatically collected into `/api/quota` with `source: "plugin"` and preserved across transient probe failures.
- **Multi-Machine Quota Aggregation & Freshness Fields (new/additive, backward compatible)**:
  - `GET /api/quota?machine=all` and `POST /api/quota/refresh?machine=all` aggregate quota snapshots across the local hub and connected online nodes, returning optional `machines[]` (`machine`, `name`, `local`, `online`, `updated_at`, `stale`, `refreshing`, `refresh_cooldown_sec`, `error`, `agents`) alongside local `agents` for backward compatibility. Single-machine `GET /api/quota`, `GET /api/quota?machine=<id>`, and `POST /api/quota/refresh` remain unchanged.
  - Added optional fields on `/api/quota` items: `AgentQuota.stale` (`bool`, `omitempty`) and `QuotaWindow.{model, models, enforcing, over}` (`omitempty`).
- **Optional Router Topic Tagging (additive, backward compatible)**:
  - `Entry` (`GET /api/super`, `GET /api/super/earlier`, `GET /api/super/thread`, `GET /api/super/search`, SSE `super` snapshots) and `Worker` (`GET /api/super`, SSE `super` snapshots) add optional string field `topic` (`omitempty`).
  - `POST /api/super/reply` and `POST /api/super/spawn` accept optional request field `topic` (`string`) and return optional response field `topic` when non-empty; CLI adds `calico reply --topic` and `calico spawn --topic`.
- **Integrations Reachable Webhook Base URL (additive, backward compatible)**:
  - `GET /api/super/integrations` adds optional string field `hook_base_url` carrying the hub's preferred non-loopback HTTP(S) base URL (omitted when only loopback addresses are available).
- **Breaking changes**: None (all new routes/query parameters, optional JSON fields, plugin `quota` contract, and CLI flags are strictly additive and backward compatible).

---

## v0.3.30 (2026-12-01)

### Highlights

- **Generic Local Plugins Management Plane under Automation → Integrations (`internal/calico/{local_plugins.go,local_plugins_api.go,local_plugins_test.go,agent_plugin.go,gitforge_cli.go,integration.go,super.go,superapi.go}`, `web/{index.html,app.js,app.css,i18n.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Added a declarative local plugin manager (`~/.calico/plugins/<id>/plugin.json`) supporting `service`, `provider`, and `bridge` plugins alongside zero-breaking read-only projections for legacy `~/.calico/providers/*.json` and `~/.calico/agents/*.json`.
  - Enforced strict manifest validation (ID/SemVer/path-traversal/write-bit guards), direct `argv` execution without shell interpolation, per-plugin mutexes, bounded timeouts, cached concurrent status probes, secret isolation in `~/.calico/secrets.json` (`0600`) under `plugin:<id>` (never echoed over HTTP and redacted from logs/errors), two-step read-only preview + confirmed install/update flows (local paths and HTTPS/SSH Git sources with TOCTOU manifest digest verification), and safe uninstall with optional config backup/restore.
  - Added Built-in integrations and Local plugins sections under Automation → Integrations with live status dots, toggle switches, a 3-tab Overview/Config/Logs modal, and a 2-step Install Local Plugin modal with bilingual copy, Safari/WebKit top-layer parity, mobile single-column grid fit, and static `docs/demo/` sync.
- **Outbound-Only Pals Long-Poll Fallback, Dual-Stack IPv6 Auto-Discovery & Collapsed Overview List (`internal/calico/{peer.go,peer_api.go,peer_pull.go,peer_identity.go,hub.go,server.go,main.go,db.go,cli.go,super.go,peer_pull_test.go,peer_ipv6_test.go,peer_overview_collapse_test.go,chat_render_perf_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Enabled Calico hubs behind NAT, corporate Wi-Fi, or loopback-only setups to pair and exchange bidirectional messages with a reachable hub without inbound ports or relay servers: pairing omits loopback-only addresses or probes for 2s before falling back transparently to `pull_server`/`pull_client`, served by single-endpoint long-poll (`GET /api/peer/poll`) backed by a transient SQLite `peer_outbox` (per-peer 64 msgs / 4 MB, global 512 msgs / 32 MB, 7-day TTL, card coalescing, peer-scoped transactional delete-on-ACK) while preserving the approval-first `403` boundary on `pending_incoming` peers and surfacing zero-jargon Web UI status dots, queued counts, and loopback guidance.
  - Added dual-stack IPv6 auto-discovery and multi-address failover: records the bound listener IP to distinguish dual-stack wildcards (`:7788` / `0.0.0.0:7788` / `[::]:7788`) from explicit IPv4 binds, carries routable global unicast / ULA IPv6 candidates alongside IPv4/`-url` addresses in `peerAddrs`, compact v2 invites, and handshake merges (rejecting link-local, multicast, unspecified, and zoned literals), bounds per-candidate TCP dial timeout for prompt IPv4↔IPv6 failover while persisting the working address first, and wraps long IPv6 addresses cleanly on mobile.
  - Collapsed the Automation → Integrations Connected pals overview list (`.peer-ov-list`) to 5 rows by default while keeping all `pending_incoming` requests pinned and visible at the top, adding an inline monochrome expand/collapse footer toggle that preserves expanded state across live SSE/poll refreshes.
- **Same-CWD Transcript Cross-Read Prevention, Claude Transcript Fallback & Worker Startup Timeout Degradation (`internal/calico/{session_guard.go,agy.go,claude_guess.go,codex_guess.go,chat.go,server.go,super.go,superapi.go,titles.go,worker_gc.go,hub.go,transcript_cross_read_test.go,claude_guess_test.go,codex_guess_test.go,worker_startup_term_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Prevented newly spawned agents in the same working directory from misbinding to earlier or sibling transcripts across Antigravity, Codex, Claude Code, and remote `calico node` machines via an exclusive claimed-session set (live herdr sessions, canonicalized claims, active/ended workers, and archived history), a strict birth-time lower bound (`markStarted` before launch, whole-second RFC3339 granularity, removing 10s backward slack), concurrent same-second disambiguation (worker identity, first-prompt matching, Codex subagent exclusion, Antigravity `transcript_full.jsonl` reads, and explicit `--session-id` UUIDs for fresh Claude Code launches), node tunnel metadata sync, and pane/name reuse guards on `Super.transcripts` and title lookups.
  - Added `guessClaude` transcript discovery fallback when Claude Code's `SessionStart` hook is missing or overwritten, and added Web UI worker startup timeout degradation showing latest terminal output and direct terminal shortcuts when structured transcripts do not appear promptly.
- **Persistent Feishu Inbound Topic Anchoring, Worker Report Tracing & `/api/super/say` Anchor Persistence (`internal/calico/{db.go,feishu_ws.go,store.go,super.go,superapi.go,cli.go,feishu_origin_test.go}`)**:
  - Persisted inbound Feishu chat/topic/message anchors in SQLite (`feishu_origins`) and recorded originating entries on workers (`workers.origin_entry`, `spawn --origin` or unambiguous auto-capture) so replies, worker reports, and post-restart rehydration (`rehydrateOrigins`) route back to the originating chat/topic without cross-talk into unrelated group chats.
  - Preserved a resumed worker's existing `origin_entry` on `spawn --resume` when no explicit `--origin` is passed and automatic capture is empty/ambiguous, and persisted optional Feishu source-anchor fields submitted via `POST /api/super/say` / `calico say` while blocking group or unknown chats from becoming unanchored fallback targets.
- **Model-Switch Memory Handover, Toast Banner Clearance, Reliable Quote Clicks & Adaptive Markdown Tables / Safe `<br>` (`internal/calico/{engine_switch.go,handover.go,superapi.go,toast_banner_handover_test.go,quote_click_regression_test.go,md_table_br_render_test.go}`, `web/{app.js,app.css,i18n.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Upgraded pending settings/model-switch restarts (`POST /api/super/router/restart` with `handover: true`) to run a memory handover before relaunching on the new model/settings (falling back to direct restart when the router is unavailable, and rejecting dead/errored router statuses in handover preflight), and cleared active top banners below toast notifications so toasts never obscure the restart/handover bar.
  - Preserved quote button (`.re-btn`) clicks across active text selections and live SSE redraws by removing the stale `window.getSelection()` guard, patching assistant footers/actions/bodies in place, and adding a last-rendered `allEntries` fallback in `findChatEntryById()`.
  - Whitelisted safe attribute-free `<br>` / `<br/>` / `<br />` line breaks in Markdown rendering (preserving `<br>` on Markdown table copy and flattening cleanly in plain quotes/TSV copy) alongside adaptive Markdown table column sizing and layout.

### Client / API Changes

- **Local Plugins Management API (new, auth required, additive)**:
  - `GET /api/super/plugins` (`?refresh=1`, ETag supported): lists managed local plugins (`~/.calico/plugins/<id>/plugin.json`) and read-only legacy projections (`~/.calico/providers/*.json`, `~/.calico/agents/*.json`) with aggregated summary, probe state, and capabilities.
  - `POST /api/super/plugins/install/preview` and `POST /api/super/plugins/install`: two-step read-only manifest inspection (with TOCTOU digest check) and confirmed installation from local paths or HTTPS/SSH Git repositories.
  - `POST /api/super/plugins/{id}/action`: executes lifecycle actions (`start` / `stop` / `restart` / `check`).
  - `GET /api/super/plugins/{id}/config` and `POST /api/super/plugins/{id}/config`: reads/updates schema-driven plugin configuration using `secret_set` flags only (plaintext secrets live in `~/.calico/secrets.json` and are never echoed).
  - `GET /api/super/plugins/{id}/logs` (`?lines=N`): returns redacted bounded plugin logs.
  - `POST /api/super/plugins/{id}/update`: supports dry-run update check and confirmed upgrade preserving existing `config.json`.
  - `DELETE /api/super/plugins/{id}` (`?keep_config=1|0`): uninstalls a managed local plugin with optional config retention.
  - `GET /api/super` and `GET /api/super/events` (SSE) snapshots add optional `plugins_summary` (`total`, `connected`, `error`, `disabled`, `unconfigured`).
- **Outbound-Only Pals Long-Poll & Dual-Stack IPv6 (new/additive, backward compatible)**:
  - `GET /api/peer/poll?wait=<0..30>&ack=<comma-separated-ids>` (new, peer `Bearer clp_` auth): single-endpoint long-poll delivering queued outbox events with piggybacked transactional ACK deletion; strictly returns `403` on `ack` while `pending_incoming`.
  - `POST /api/peer/pair/accept` accepts optional `accept_pull_fallback` (`bool`) and returns additive `link_mode` (`"direct"` | `"pull_server"`).
  - `PeerView` (`GET /api/super/peers`) and `PeerPingResult` add optional `link_mode`, `pull_online`, and `outbox_pending`; `SendToPeer` returns `delivery: "queued"` for `pull_server` peers; `calico peer ls` renders `-` when `primary_addr` is empty and appends `queued=N` when `outbox_pending > 0`.
  - Automatic idempotent SQLite migrations add `peers.link_mode` (`DEFAULT 'direct'`) and the transient `peer_outbox` table.
- **Feishu Source-Anchor Metadata & Worker Origin Tracing (additive, backward compatible)**:
  - `POST /api/super/say` accepts optional Feishu source-anchor fields (`source_channel`, `source_chat_id`, `source_chat_type`, `source_message_id`, `source_root_id`, `source_thread_id`, `source_open_id`, and structured `reply_target` object alias) to persist inbound chat/topic anchors in `feishu_origins`.
  - `calico say` adds matching optional flags (`--source-channel`, `--source-chat-id`, `--source-chat-type`, `--source-message-id`, `--source-root-id`, `--source-thread-id`, `--source-open-id`).
  - `POST /api/super/spawn` and `calico spawn` accept optional `origin` / `--origin` (entry or trigger ID) and expose optional `origin_entry` (`omitempty`) in spawn `202` responses and `Worker` JSON payloads.
  - Automatic idempotent SQLite migrations add the `feishu_origins` table and `workers.origin_entry` column.
- **Router Restart Handover Option (additive, backward compatible)**:
  - `POST /api/super/router/restart` accepts optional JSON `{"handover": true}`: returns `202 {"ok": true, "mode": "handover", "pct": <int>}` when a live idle router enters memory handover (or structured `409`/`503` handover errors when busy/in-progress/updating), and falls back to `202 {"ok": true, "mode": "restart"}` when the router is unavailable or `handover` is omitted.
- **Breaking changes**: None (all new routes, optional JSON fields, CLI flags, and SQLite migrations are strictly additive and backward compatible).

---

## v0.3.29 (2026-12-01)

### Highlights

- **Lightweight Sidebar Recent Task Filter & Command Palette Tasks Group (`web/{index.html,app.js,app.css,i18n.js}`, `internal/calico/{sidebar_task_search_contract_test.go,chat_render_perf_test.go}`, `docs/demo/`)**:
  - Added an in-place zero-layout-shift inline filter to the sidebar Recent section: at rest it places a single quiet magnifying-glass button in the locked 24px heading row (`#recent-head`), fades into a hairline search input (`#recent-find-input`, with mobile iOS Safari 16px anti-zoom scaling and IME/composition guards) to filter recent tasks and ended Calico workers (supporting optional status prefixes), and restores the default 3-row list cleanly on `Esc` or clear.
  - Added a restrained `Tasks` (`任务`) group above `Conversations` (`对话`) in the `#super-search` command palette with 0ms local matching (top 3 shown by default with an inline expand-all toggle), static status indicators, cross-group keyboard navigation with async merge selection preservation, and direct task-drawer opening on selection.
- **Model Catalog Cache Poisoning Fix & Popover Retry (`internal/calico/{models.go,models_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Prevented transient CLI probe failures or timeouts from poisoning the 10-minute `GET /api/models` cache with empty lists: added per-key in-flight singleflight deduplication decoupled from individual client cancellations, preserved the last known-good non-empty catalog on transient probe errors, stopped caching empty catalogs so subsequent requests retry immediately, and hardened `agy models` output parsing (ANSI/CR stripping, tab and multi-space column matching, and `exec.ErrWaitDelay` recovery when models were already printed).
  - Loaded persisted router settings in parallel with model catalogs in the top-bar Calico popover, avoided caching empty catalogs client-side, and added loading and empty-state feedback with a one-click Retry button (`refresh=1`).
- **Auto-Link Unquoted `chat:main` Replies to Latest External `source_url` (`internal/calico/{super.go,source_badge_test.go}`, `web/app.js`, `docs/demo/`)**:
  - Added a conservative `autoExternalSourceQuoteLocked` fallback in `Super.ReplyWithSource` so unquoted Calico replies in `chat:main` (when `--re` is omitted) automatically inherit a `Quote` pointing to the latest human entry carrying a valid external `source_url`, enabling the `Copy & open ↗` action while continuing to honor explicit `--re`, explicit reply `source_url`, and `--no-copy-open`.
  - Guarded against false attachment via a 1-hour recency window, stopping at the latest human entry (skipping non-external or in-place entries) and blocking when an unrelated silent option pick or a conflicting non-human trigger (router timer, scheduled routine briefing, webhook, peer message, or pre-existing worker report) arrived after that external message; suppressed redundant quote bars on consecutive Calico replies targeting the same latest human message in `web/app.js`.

### Client / API Changes

- **`GET /api/models` Caching & Refresh Behavior (behavioral, backward compatible)**:
  - Server-side `GET /api/models` deduplicates concurrent probes per normalized engine/plugin key, preserves the last known-good non-empty catalog on transient probe errors, and never caches empty catalogs for the 10-minute TTL; clients may pass `?refresh=1` to trigger a fresh probe. `ModelInfo` response JSON schema is unchanged.
- **Unquoted Main-Chat External Source Inheritance (behavioral, backward compatible)**:
  - Unquoted replies sent to `chat:main` via `POST /api/super/reply` / `calico reply` (without explicit `--re` or explicit reply `source_url`) may now carry an auto-attached `re` (`Quote`) populated with the latest external human entry's `source_label`, `source_url`, and `source_handoff` when inside the conservative 1-hour guard window. `Entry` and `Quote` JSON schemas and `--no-copy-open` opt-out semantics are unchanged.
- **Web UI Task Search**:
  - Client-only sidebar Recent inline filter and `#super-search` `Tasks` group operate on already-loaded snapshot/worker state with no new HTTP endpoints or SSE payload changes.
- **Breaking changes**: None.

---

## v0.3.28 (2026-12-01)

### Highlights

- **Mobile Main-Chat Freeze & Unresponsive Tap Fix After Returning from Worker (`web/{app.js,app.css,index.html,quota.js}`, `internal/calico/mobile_worker_return_freeze_test.go`, `docs/demo/`)**:
  - Eliminated mobile (especially iOS Safari / WebKit PWA) main-chat freezes and dead taps when returning from a Worker screen (`#/p`, `#/h`, or worker drawer) back to `#/calico`.
  - Replaced `content-visibility: hidden` on `#v-calico.is-parked`, `.side-drawer[hidden]`, and mobile `.main`/`.side` panels under `@supports (-webkit-touch-callout: none)` with `visibility: hidden` / `display: none` + `pointer-events: none` so WebKit never retains ghost compositor hit-test layers; forced hit-test geometry refresh and viewport reconciliation on return; marked initially hidden drawers (`#file-view`, `#worker-drawer`) `inert`; cleared lingering drawer scrims and pending hide timers (`syncDrawerScrimsForViewport`, `_cancelSheetDrag`); and added window-level pointer release, cancel, blur, and visibility-change cleanup to sheet drag gestures in `web/quota.js`.
- **Stale `working` Recovery & Nightly Memory Dream Resilience (`internal/calico/{dream.go,fleet.go,super.go,dream_test.go}`)**:
  - Added screen-verified stale-`working` detection (`screenLooksIdle`, `screenLooksActivelyWorking`, `hasWorkingSpinnerTitle`, `PromptPaneDirect`, `ForgetName`, `resetRouterTurnStateLocked`): when a router pane remains labeled `working` (e.g., from a leftover terminal title spinner) while its detection screen has settled on an idle prompt with no active working, dialog, or background-task cues, turn delivery and nightly memory dreams proceed cleanly instead of stalling or triggering false watchdog nudges, while genuinely busy turns smoothly defer nightly dreams without interruption.
  - Hardened nightly dream launch and retry handling (`launchAndPromptDream`, `nightlyDreamWindowEndLocked`): automatically relaunches a clean dream session on transient startup failures, backs off nightly retries (`5m → 15m`) within the 3-hour nightly window, defers the main-chat start event until the dream session actually launches, and surfaces human-friendly failure messages without raw internal error codes.
- **Always-Visible "Copy & open ↗", Persistent Clicked State, Explicit `--no-copy-open`, Native App Handoff & Hidden `source_context` (`internal/calico/{cli.go,integration.go,store.go,super.go,superapi.go,source_badge_test.go}`, `web/{app.js,app.css,cache.js,i18n.js}`, `docs/demo/`)**:
  - Kept the restrained monochrome `Copy & open ↗` (`复制并跳转 ↗`) action always visible on eligible Calico replies across desktop and touch (`@media (hover: none)`) while sibling buttons stay reveal-on-hover/focus; persisted clicked entries in `localStorage` (`calico.copyOpenUsed`, bounded to 200 IDs) as `✓ Copied ↗` (`✓ 已复制 ↗`) synchronized across main chat and thread drawer while remaining re-clickable; automatically hid the button on progress replies containing worker chips; and added an explicit `calico reply --no-copy-open` (`Entry.NoCopyOpen`) opt-out for intermediate receipts.
  - Formatted copy-and-open text via `markdownToChatPlainText` for clean pasting into external chat apps (stripping emphasis/headings/rules/callouts while preserving code fences, `snake_case`/math, formatted lists, and `label (url)` links, plus a deduplicated `\n\n— Calico` signature) without altering regular Copy raw Markdown or visible chat bubbles.
  - Extended `source_url` validation across backend, frontend, and cache compaction to allow safe RFC 3986 custom native app schemes (`<scheme>://`) alongside `http(s)://` while continuing to block dangerous/browser-internal schemes (`javascript:`, `data:`, `vbscript:`, `file:`, `blob:`, `about:`, `chrome:`, `edge:`, `view-source:`, etc.), credentials, control/whitespace characters, and oversized URLs; dispatched native app links and iOS/iPadOS Safari/PWA Universal Link handoffs (`source_handoff: true`) via same-window gesture navigation (`target="_self"`, `rel="noreferrer"`) with zero blank tabs or stuck `SFSafariViewController`.
  - Added optional hidden `source_context` (4,000-rune UTF-8-safe cap) on `POST /api/super/say`, `calico say --source-context`, and `HumanEvent` so external background context is prepended as a `[context]` block in Router triggers and `calico show` while keeping `Entry.Text` and UI bubbles clean, and surfaced `source_label` (`· via <source_label>`) in router trigger headers and `calico show`.
- **Installer `CALICO_NO_HERDR` Opt-Out & Leak-Free Install Tests (`docs/install.sh`, `internal/calico/{install_script_test.go,ipv6_test.go}`)**:
  - Updated `check_herdr()` in `docs/install.sh` to return immediately whenever `CALICO_NO_HERDR` is set and non-zero (POSIX `/bin/sh` compatible), preventing opted-out installs on hosts with an existing `herdr` binary from probing `herdr` status, spawning orphan `herdr server` daemons, or inspecting agent integrations.
  - Isolated `HERDR_SOCKET_PATH` in `t.TempDir()` across all `install.sh` unit tests with `t.Cleanup` leak checks verifying zero lingering `herdr` sockets, state files, or background processes.

### Client / API Changes

- **Copy & Open Opt-Out & Persistent Clicked State (additive, backward compatible)**:
  - `POST /api/super/reply` accepts optional JSON boolean `no_copy_open` (`bool`, `omitempty`).
  - `Entry` JSON emitted by `GET /api/super`, `GET /api/super/events` (SSE), `GET /api/super/earlier`, `GET /api/super/thread`, and `GET /api/super/search` adds optional `no_copy_open` (`bool`, `omitempty`), persisted inside the entry JSON payload with no SQLite schema migration required.
  - CLI adds `calico reply --no-copy-open`; Go `Super.ReplyWithSource` adds an optional trailing variadic `noCopyOpen ...bool` parameter.
  - Web UI persists clicked copy-and-open entry IDs client-side in `localStorage` under `calico.copyOpenUsed` (capped at the 200 most recent IDs).
- **Native App `source_url` Schemes & Hidden `source_context` (additive, backward compatible)**:
  - `source_url` on `POST /api/super/say`, `POST /api/super/reply`, `calico say --source-url`, and `calico reply --source-url` now accepts safe RFC 3986 custom native app schemes (`<scheme>://...`) in addition to `http://` and `https://` while blocking dangerous/browser-internal schemes, embedded credentials, control/whitespace characters, and URLs exceeding 2048 bytes.
  - `POST /api/super/say` accepts optional JSON field `source_context` (`string`, normalized and capped at 4,000 runes); never emitted on `Entry` or UI snapshots, and carried as `omitempty` `source_context` (alongside `omitempty` `source_label`) on internal `Trigger` JSON for Router delivery and `calico show`.
  - CLI adds `calico say --source-context`; Go `HumanEvent` adds optional `SourceContext` (`string`) field.
- **Installer Opt-Out Behavior**:
  - `docs/install.sh` skips all `check_herdr()` probes, daemon launches, and integration checks when `CALICO_NO_HERDR` is set and non-zero (`0` or unset preserves default behavior).
- **Breaking changes**: None (all new fields, URL scheme support, and CLI flags are additive and backward compatible).

---

## v0.3.27 (2026-12-01)

### Highlights

- **Generic External Source Badge, One-Click "Copy & open ↗" Reply Action & Zero-Blank-Tab App Handoff (`internal/calico/{cli.go,db.go,integration.go,store.go,super.go,superapi.go,source_badge_test.go}`, `web/{app.js,app.css,cache.js,i18n.js}`, `docs/demo/`)**:
  - Added optional external origin metadata (`source_label`, `source_url`, `source_handoff`) with idempotent SQLite `entries` column migrations, strict `http://`/`https://` allowlist validation (blocking `javascript:`, `data:`, embedded credentials, control characters, and relative or oversized URLs), 80-rune normalized label caps, and quote inheritance so replies remain jumpable even after history trims.
  - Rendered restrained monochrome `.src-badge` origin capsules in main chat bubbles, the focus thread drawer, and search results while leaving plain messages untouched; added a compact one-click `Copy & open ↗` (`复制并跳转 ↗`) action on Calico replies with a direct or inherited `source_url`; and automatically reclaimed temporary browser/PWA app-handoff stub tabs on return (`source_handoff: true`) while preserving native Universal Link dispatch on iOS/iPadOS WebKit.
- **Thread Drawer Title Prefix Skipping & Sibling Branch Rail Separation (`web/{app.js,app.css}`, `internal/calico/{reply_thread_test.go,term_drawer_anchor_perf_test.go}`, `docs/demo/`)**:
  - Upgraded thread title extraction (`threadTitleFromText` / `threadFullTitleText`) to skip leading short Chinese and English acknowledgments/greetings (e.g., `收到`, `好的`, `明白`, `OK`, `Got it`, `Sure`, `Thanks`, including chained or multi-line prefixes) when substantive content follows, while preserving standalone acknowledgments, contrast conjunctions, non-delimited phrases, and worker-topic prefixes, and clipping long titles cleanly by visual width without splitting surrogate pairs.
  - Separated sibling reply branches in the thread drawer by breaking the left vertical rail via CSS `:has(+ .td-node.is-branch)` (preserving keyed DOM reuse with zero forced reflow), adding a restrained monochrome branch-origin divider strictly inside the node border-box (safe under `content-visibility: auto`), and removing the double vertical border on branched content across light and dark themes.
- **Mobile Keyboard Open/Close Jank Elimination (`web/{app.js,app.css}`, `internal/calico/{chat_render_perf_test.go,mobile_send_jank_test.go,mobile_worker_drawer_jank_test.go}`, `docs/demo/`)**:
  - Eliminated full-document style recalculations and giant clip repaints during iOS/iPadOS/Android soft-keyboard transitions by registering non-inheriting `@property --vh` and mirroring `--vh` onto fixed overlay/composer consumers after FLIP settles, holding pre-shrink height on the viewport-sized scroller with a synchronized rAF `translate3d` glide instead of transforming `#super-thread`, disabling non-composited focus transitions on coarse-pointer composers, and guarding `ResizeObserver`/resize/SSE contention and active jump loops while keyboard animations run.
- **Main-Chat Search Jump Accuracy, Cross-Page `in_place` Resolution & Keyboard Dismiss Convergence (`internal/calico/{db.go,store.go,super.go,superapi.go,search_test.go,search_jump_positioning_test.go}`, `web/{app.js,app.css}`, `docs/demo/`)**:
  - Mapped hidden `in_place` user replies in `GET /api/super/search` to their visible parent bubbles (`in_place` / `target_id`), filtered un-jumpable orphan/hidden entries so every search hit maps 1:1 to a rendered DOM element, and increased `GET /api/super/earlier` context cushion to 36 entries with nil-DB guards.
  - Added an `activeJump` lifecycle independent of `.flash` with multi-frame `rAF` + `ResizeObserver` + `visualViewport` convergence (within 2px across async Mermaid/image/math expansion and delayed mobile soft-keyboard dismissal), cross-page `in_place` target re-resolution without infinite paging or `olderMore` poisoning on transient errors, and synchronized `.flash` highlights on both target bubbles and matched `in_place` receipts.

### Client / API Changes

- **External Source Metadata (additive, backward compatible)**:
  - `POST /api/super/say` and `POST /api/super/reply` accept optional JSON fields `source_label` (`string`, control characters stripped, whitespace normalized, max 80 runes), `source_url` (`string`, strict `http://` or `https://` allowlist up to 2048 bytes; invalid schemes/credentials/relative URLs are dropped), and `source_handoff` (`bool`, ignored unless a valid `source_url` is present).
  - `GET /api/super`, `GET /api/super/events` (SSE), `GET /api/super/earlier`, `GET /api/super/thread`, and `GET /api/super/search` emit optional `omitempty` `source_label`, `source_url`, and `source_handoff` fields on entries, embedded quotes (`re`), and search hits; older clients safely ignore these fields and existing SQLite databases migrate idempotently on startup.
  - `calico say` and `calico reply` accept optional `--source-label`, `--source-url`, and `--source-handoff` CLI flags (before or after positional arguments); Go `HumanEvent` adds matching optional `SourceLabel`, `SourceURL`, and `SourceHandoff` fields.
- **Main-Chat Search Hit Resolution (additive, backward compatible)**:
  - `GET /api/super/search` (`SearchHit`) adds optional `omitempty` `in_place` (`bool`) and `target_id` (`string`) fields when a match resolves a hidden `in_place` user reply to its visible parent bubble; `GET /api/super/earlier` raises its context cushion to 36 entries.
- **Breaking changes**: None (all new fields, CLI flags, and SQLite column migrations are additive and backward compatible).

---

## v0.3.26 (2026-12-01)

### Highlights

- **Cursor as Main Router Agent with ACP Context Usage & Handover (`internal/calico/{acp_bridge.go,agents.go,bridge_common.go,context.go,dream.go,engine_switch.go,handover.go,history.go,onboarding.go,super.go,superapi.go,context_test.go,cursor_bridge_test.go,engine_switch_test.go,engine_switch_contract_test.go,handover_api_test.go,onboarding_test.go,onboarding_contract_test.go}`, `web/{app.js,i18n.js}`, `README.md`, `README.zh-CN.md`, `docs/demo/`)**:
  - Enabled Cursor (`cursor-agent acp`) as a built-in Calico main router agent alongside Claude Code, Codex, Antigravity, and standalone local plugins — selectable in Settings → Calico Agent, the top-bar engine switcher, and zero-CLI onboarding — while keeping `doubao`/`pi`/`omp` worker-only and preserving default auto-detection (thanks to `@patric-lynn` for contributing PR #9).
  - Hardened three boundary integrations on top of the unified local engine plugin architecture: persisted ACP `usage_update` notifications and `session/prompt` usage payloads for accurate context metering and automatic/manual handover on Cursor and standalone ACP plugins without leaking Claude window settings; retained the `> [calico]` ACP turn-boundary anchor in `routerScreenError` so stale errors never bleed into clean turns; and skipped TUI `engine_overrides` lookup for built-in bridge kinds (`cursor`) so overrides never shadow `cursor-agent`.
- **Reordered & Collapsible Recommended Timers + Upgraded Official Routine Prompts (`internal/calico/{briefing.go,briefing_test.go,memory_perf_test.go,recommended_timers_contract_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Reordered Automation → Timers when custom schedules exist so user-created schedules appear first while the built-in Recommended section moves below and collapses by default into a compact expandable summary (`{n} presets` / `{on}/{total} on`), with live SSE updates that preserve open modals and selects.
  - Upgraded the three official routine prompt kernels (`morning_brief`, `weekly_review`, `stale_follow`): Morning Brief combines active long-term tracks, 24h completions, in-flight/pending items, and today's checkpoints; Weekly Review focuses on weekly track milestones, >7d stalled debt, and next-week priorities; when Weekly Review and Morning Brief share the exact same scheduled time slot (e.g., Monday 09:00), both gates evaluate together and merge into a single combined `morning_weekly` brief; and all routine prompts enforce an anti-duplicate `--opt` rule so open pending decision cards are reminded in plain text without spawning duplicate option buttons.
- **Chinese Default Pals Card Names (`<name>的 Calico`) & Silent Startup Migration (`internal/calico/{peer_default_name.go,peer.go,default_hub_name_test.go,pal_default_name_chain_test.go,i18n_test.go,join_page_test.go}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Upgraded Chinese default Calico's Pals hub card names to `<name>的 Calico` for CJK/non-ASCII endings and `<name> 的 Calico` with automatic spacing after ASCII letters/digits (with neutral fallbacks `我的 Calico` and `好友的 Calico`).
  - Added a silent, idempotent startup migration for existing unconfirmed (`!hubNameConfirmed`) legacy `<prefix>的边牧` card names while leaving manually renamed or confirmed card names untouched.

### Client / API Changes

- **Cursor Main Router Support (additive, backward compatible)**:
  - `GET /api/super/engines`, `GET /api/super/onboarding`, and `POST /api/super/onboarding/detect` now expose `"cursor"` (`router: true`, `kind: "cursor"`, binary `cursor-agent`) as a router-capable built-in engine.
  - `POST /api/super/router/engine` accepts `{"kind": "cursor", ...}`, and `POST /api/super/settings` accepts `router_kind: "cursor"` (normalizing `"cursor-agent"` to `"cursor"`, preserving parameterized models, and clearing unsupported `router_effort`).
  - `GET /api/super` (`router.context_used`, `router.context_window`) and `POST /api/super/handover` now parse and surface ACP bridge transcript usage (`type: "usage"` log entries) for both built-in `cursor` and standalone local ACP plugin routers.
- **Official Routines & Pals Default Name (additive / behavioral)**:
  - When `morning_brief` and `weekly_review` fire together on the same scheduled time slot, the combined system trigger uses source/key `routine:morning_weekly` and records both routines complete for that date.
  - Unconfirmed (`peer_hub_name_confirmed != "1"`) legacy `peer_hub_name` values ending with `的边牧` are silently migrated on startup to `<prefix>的 Calico` / `<prefix> 的 Calico` (`我的 Calico` fallback); `GET /api/super/peers` schema is unchanged.
- **Breaking changes**: None.

---

## v0.3.25 (2026-12-01)

### Highlights

- **Unified Local Engine Plugins & Built-In Command Overrides (`docs/agent-plugins.md`, `internal/calico/{agent_plugin.go,acp_bridge.go,agents.go,models.go,engine_switch.go,server.go,super.go,superapi.go,store.go,fleet.go,hub.go,node.go,cli.go,titles.go,agent_plugin_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Added a unified `~/.calico/agents/*.json` local engine plugin registry supporting standalone local ACP v1 stdio engines (`"protocol": "acp"`, driven via `calico _bridge <id>`) and built-in TUI engine command overrides or custom TUI engines (`"protocol": "tui"`, forwarding `HERDR_AGENT=<detect_as>`), with dynamic `models_command` discovery, per-machine multi-node fleet discovery over the yamux tunnel, and in-UI configuration under Automation → Settings → Local engines & command overrides (plugin `env` values are never exposed over HTTP APIs).
- **Plan A Restrained Sidebar Hierarchy, Herd Three-State & In-Place Queued Meta (`web/{index.html,app.js,app.css,i18n.js}`, `internal/calico/{sidebar_plan_a_contract_test.go,auto_nav_queue_contract_test.go,sidebar_stable_sort_test.go}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Refined sidebar visual hierarchy: kept Chat with Calico as the primary `600`-weight entry, slimmed Automation to a single-line secondary row whose compact meta (`#nav-auto-sub`) replaces in place with a lightweight breathing-dot `Queued N` indicator when messages are queued (keeping integration errors at highest priority and retiring the extra pill box), merged blocked rows pinned atop `#live-list` with an amber micro-bar, distinguished running / freshly finished unread / read-done herd states with persisted seen signatures, defaulted Recent history to 3 rows with an inline expand/collapse toggle, and updated the footer device entry to a structured online-count status label.
- **Custom Assistant Nickname & Avatar with Pals Avatar Sync (`internal/calico/{identity.go,identity_api.go,peer_identity.go,peer.go,peer_api.go,db.go,identity_test.go,identity_api_test.go,assistant_identity_contract_test.go,assistant_avatar_peer_sync_test.go}`, `web/{app.js,app.css,i18n.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Added assistant personalization in Settings (nickname up to 32 runes and uploaded bitmap avatar center-cropped to 128px WebP/JPEG ≤64 KiB with magic-byte sniffing, strict SVG/URL rejection, and one-click reset) applied across main chat, thinking header, popover, sidebar entry, and Pals Calico card while leaving brand logo and favicon intact.
  - Synced custom assistant avatars across Calico's Pals over pair accept/activate, ping, inbox, and a dedicated `POST /api/peer/card` fan-out (with idempotent `peers.avatar` SQLite migration and fail-closed sanitization), keeping full compatibility with older nodes.
- **Generic-Safe Five-Level Default Pals Card Name & First-Run Name Guidance (`internal/calico/{peer_default_name.go,peer.go,peer_api.go,pal_default_name_chain_test.go,pal_name_guidance_contract_test.go,default_hub_name_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Resolved fresh hub card names through an open-source-safe five-level fallback chain (`lark-cli` userName → global `git user.name` → `git user.email` local part → OS GECOS/login name → short hostname) filtering generic placeholders and email-domain principal collisions, tracked via `peer_hub_name_confirmed` and paired with quiet first-run naming guidance before sharing invites or enabling Pals.
- **Smart Pending Resolution, Duplicate Option Auto-Supersede & `--check` Action Clarity (`internal/calico/{smart_pending.go,dup_opts.go,store.go,super.go,superapi.go,cli.go,smart_pending_test.go,dup_opts_test.go,pending_check_ux_contract_test.go,pending_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Added three surgical pending resolution rules: (1) quoted text replies automatically settle referenced open/receded `--opt` and `--check` cards as `"custom"` with a quiet "Replied" receipt; (2) an immediate unquoted reply softly recedes only an immediately preceding open `--opt` card sent within 5 minutes (`state: "receded"`, leaving pending counts/bar while staying clickable in-stream without touching earlier async cards or `--check` items); (3) added a thread-scoped batch "Dismiss all" action on `#pending-bar` when pending count ≥2.
  - Auto-superseded exact or near-duplicate (`Jaccard ≥ 0.67` with ≥2 shared labels) same-thread `--opt` cards with chain-compressed `"superseded"` receipts linking to the newest live prompt (`View the newer prompt`), kept option capsules single-line with ellipsis at narrow widths, split unclicked `--check` actions (`Mark as done`) from settled receipts (`✓ Done`) with one-click bar dismiss, and clarified `ROUTER.md` guidance on `--check` vs `--opt` for offline human todos.
- **Worker API Error Marking, Exponential-Backoff Retry & Clean Startup Stream (`internal/calico/{worker_error.go,worker_error_test.go,store.go,super.go,server.go,worker_startup_term_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Detected upstream model API failures (`502`/`503`/`504`/`429`, overloaded/rate-limit/stream/auth/quota/invalid-model errors) across transcript output and terminal tail so errored turns are never mislabeled as `done`, persisted `last_error`/`retry_count`, added automatic exponential-backoff retry (up to 2 retries at `15s → 45s`) for transient errors with explicit `retrying` / `error` status indicators across sidebar, rail, chips, and drawers.
  - Hid raw startup terminal boot noise in Worker conversation streams behind a clean `"Starting up…"` placeholder until structured dialogue arrives.
- **Background Service Proxy Inheritance, `calico service sync-env` & Login-Card One-Click Retry (`docs/install.sh`, `internal/calico/{service_env.go,main.go,cli.go,service_env_test.go,install_script_test.go,login_hint_contract_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Updated `install.sh` to capture terminal proxy environment variables (`http_proxy`/`https_proxy`/`all_proxy`/`no_proxy`, both cases) into macOS launchd plists and Linux `systemd --user` units, and added `calico service sync-env` to idempotently sync proxy env (merging `127.0.0.1,localhost,::1` into `no_proxy`/`NO_PROXY`) into background services.
  - Added a restrained auth/proxy hint with a one-click `"Signed in — Retry"` button on login/auth ask cards in both live and historical views (restarting the stuck router workspace via `POST /api/super/router/restart`).
- **Custom Computer & Paired Device Names, Passwordless Node Loopback SSO & Pair-Code Auto-Rotation (`internal/calico/{device_rename.go,hub.go,local_ui.go,fleet.go,node.go,server.go,device_rename_test.go,device_rename_contract_test.go,pair_code_stale_test.go,pair_code_stale_contract_test.go}`, `web/{app.js,app.css,i18n.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Added additive, inline-editable display aliases (≤40 runes) for the hub computer, remote `calico node` machines, and paired browser/phone devices without changing routing identities or hostnames.
  - Eliminated double pairing on node auto-opened loopback UI (`127.0.0.1:17788`) by exchanging the node's machine credential via `POST /api/node/local-session` into a persisted `HttpOnly` loopback browser session cookie (`ui_token` in `node.json`), and added `GET /api/pair/status` polling on Devices to automatically rotate consumed or expired pairing codes with a manual refresh button.
- **Recommended Timers Relocation, Always-Notify Push Switch & Onboarding Clarifications (`internal/calico/{onboarding.go,store.go,super.go,integration.go,recommended_timers_contract_test.go,always_notify_test.go,onboarding_test.go,onboarding_contract_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/demo/`)**:
  - Moved the three built-in routine presets (Daily Morning Brief, Weekly Review, Stale-item Nudge) from Settings into Automation → Timers under a dedicated Recommended partition while preserving full-struct Settings saves and a quick jump link.
  - Added a minimal `"Always notify"` (`settings.always_notify`) toggle under Integrations advanced settings so configured Feishu/webhook channels can still push while Web UI is open and active.
  - Clarified desktop App vs CLI requirements in zero-CLI onboarding (with macOS-only `desktop_installed` bundle detection), corrected the Antigravity CLI install command to `curl -fsSL https://antigravity.google/cli/install.sh | bash`, and centered empty-chat ready prompts as lightweight outlined pills.
- **Web Terminal UX (Fixes #10), Inline Chip Baseline Alignment & Worker Drawer Model Residue Fix (`web/{app.js,app.css,i18n.js}`, `internal/calico/{web_term_ux_issue10_test.go,inline_chip_align_test.go,wd_model_switch_test.go}`, `docs/demo/`)**:
  - Restored blinking terminal cursor (respecting `prefers-reduced-motion` and DECTCEM visibility), added multiline copy on `Cmd+C` / `Ctrl+C` / `Ctrl+Shift+C` without sending `SIGINT` while selected (deferring live SSE redraws during pointer drag/selection), and registered a zero-dependency native xterm URL + OSC 8 link provider with safe `http`/`https`-only opening (fixes #10).
  - Fixed ~3–4px downward sink on inline file chips and entity pills via out-of-flow icon centering and native baseline alignment (`overflow: clip`), and cleared cached `_html` / stale model labels synchronously across worker drawer and standalone pane switches.

### Client / API Changes

- **Local Engine Plugins & Command Overrides (new, auth required, additive)**:
  - Registry file schema at `~/.calico/agents/*.json` supporting `protocol: "acp" | "tui"`, `id`, `label`, `icon`, `command`, `args`, `env` (never returned over HTTP), `models`, `models_command`, `default_model`, `efforts`, `default_effort`, `model_env`/`model_flag`/`effort_env`/`effort_flag`/`cwd_flag`/`bypass_args`/`detect_as`.
  - `GET /api/agent-plugins` (supports `?machine=<id>` yamux forwarding to remote nodes): returns `{dir, plugins: [{id, label, subtitle?, description?, icon?, protocol, command, resolved_bin?, installed, builtin_override, ...}], errors: [{file, error}]}`.
  - `Settings` (`GET/POST /api/super/settings`) adds optional `engine_overrides` map (`map[string]{command, args?, env?, detect_as?}`) and `always_notify` (`bool`, default `false`; also surfaced in `GET /api/super/integrations` under `notify.always_notify`).
  - `GET /api/models?kind=<plugin-id>&machine=<id>` and `calico spawn --kind <plugin-id>` support registered plugins across hub and connected nodes; internal bridge entrypoint `calico _bridge <id>`.
- **Assistant Identity & Pals Avatar / Name-Auto Sync (new/additive)**:
  - `GET /api/identity` and `POST /api/identity` (auth required): read/update `{assistant_name?, assistant_avatar?, reset?}` returning `{name, assistant_name, assistant_avatar, default_name, max_name_runes, max_avatar_bytes}` (`assistant_name` ≤32 runes; `assistant_avatar` bitmap data URL `image/png|jpeg|webp` ≤64 KiB decoded, SVG/URLs rejected).
  - `POST /api/peer/card` (peer-authenticated): pushes local sanitized `avatar` updates to active peers; `GET /api/peer/ping`, pair accept/activate, and peer inbox envelopes carry optional sanitized `avatar` (envelope limit raised to 256 KB); idempotent SQLite migration adds `peers.avatar`.
  - `GET /api/super/peers` adds `name_auto` (`bool`), `hub_avatar` (`string`), and per-peer `avatar` (`omitempty`); `POST /api/super/peers/settings` adds `name_auto` in response.
- **Smart Pending Resolution & Duplicate Option Deduplication (new/additive)**:
  - `POST /api/super/dismiss-all` (new, auth required): accepts optional `{thread?, ids?}` and returns `{ok: true, dismissed: [...], count: <int>}` (idempotent, thread-scoped, broadcast via existing SSE stream).
  - `POST /api/super/say` accepts optional `reply_to` as an alias for `re`; quoted replies settle referenced open/receded `--opt` and `--check` cards (`pick.state = "custom"`).
  - `Entry.pick.state` adds `"receded"` (immediate unquoted reply within 5 minutes) and `"superseded"` (with `pick.by` pointing to the newer entry ID on duplicate `--opt` cards).
- **Worker Error & Auto-Retry State (additive, backward compatible)**:
  - `Worker.status` adds `"error"` and `"retrying"` alongside existing states; `Worker` JSON adds optional `last_error` (`string`, `omitempty`) and `retry_count` (`int`, `omitempty`), surfaced in `/api/super`, `/api/state`, and `/api/panes` chat overlays.
- **Computer & Paired Device Aliases (new/additive)**:
  - `POST /api/devices/{id}/rename` and `POST /api/machine/rename` (auth required): accept `{"alias": "..."}` (and `"id"` on `/api/machine/rename`, `""` for hub; ≤40 runes, blank clears) returning `{ok, id, kind, alias}` (`400 {error: "alias_too_long", max: 40}`, `404` on unknown ID).
  - `GET /api/devices` and `GET /api/state` add optional `alias` (`omitempty`) on `Device`, `hub`, and `Machine` objects while leaving raw `name` unchanged.
- **Pairing Code Status & Node Loopback SSO (new/additive)**:
  - `GET /api/pair/status?code=<c>` (auth required, `Cache-Control: no-store`): returns code lifecycle status (`active | used | expired | unknown`, `kind`, expiry).
  - `POST /api/node/local-session` (self-authenticated machine-token-only route, `Cache-Control: no-store`): exchanges a node's `machine` credential (and optional persisted `ui_token`) for a regular `browser` session token (`{token, id?}`) used by the node loopback proxy to plant an `HttpOnly; SameSite=Lax` `calico_token` cookie; `node.json` adds optional `ui_token` (`omitempty`).
- **Onboarding & CLI (additive)**:
  - `GET /api/super/onboarding` and `POST /api/super/onboarding/detect` add macOS-only optional `desktop_installed` (`bool`, `omitempty`) on each `clis[]` item.
  - CLI adds `calico service sync-env [--service auto|hub|node|all] [--dry-run] [--no-restart]`.
- **Breaking changes**: None (all new routes, JSON fields, worker/pick states, CLI subcommands, and SQLite migrations are additive and backward compatible).

---

## v0.3.24 (2026-11-30)

### Highlights

- **Style A Frameless Empty-Chat Onboarding & Inline Boot Watchdog (`web/{index.html,app.js,app.css,i18n.js}`, `internal/calico/{onboarding.go,superapi.go,super.go,server.go,onboarding_test.go,onboarding_contract_test.go}`, `docs/demo/`)**:
  - Replaced empty/not-ready chat states with a centered, frameless four-phase onboarding flow (`ready`, `pick`, `none`, `fail`) scoped strictly to history-free conversations: ready state surfaces the Border Calico mark, clickable engine status (opening the real header popover), and three one-click starter prompts; `pick` offers detected engines and model chips to launch Calico directly; `none` provides a supported-CLI checklist (`Claude Code`, `Codex`, `Antigravity`, `Cursor`) with copy-install commands and full rescan; `fail` shows a localized reason keyed by a stable 7-code classifier, collapsible technical diagnostics, one-click alternate engine switch, and retry launch.
  - Added a zero-dependency inline boot watchdog (~3.5s) in `web/index.html` that displays a light/dark, bilingual reload alert if the app bundle fails to initialize, cancelled immediately once `web/app.js` boots.
- **Plan B Immersive Header, Scalable Engine Dropdown & Co-Located Thinking Ring (`web/{index.html,app.js,app.css,i18n.js}`, `internal/calico/{engine_switch.go,handover.go,superapi.go,engine_switch_test.go,engine_switch_contract_test.go,handover_api_test.go,mobile_header_polish_test.go}`, `docs/demo/`)**:
  - Streamlined the top bar into a status-only bar (Calico wordmark, living dot, human-readable status, and an amber micro-nudge only when context usage reaches `≥75%`), moving engine/model selection, exact context token meter, and manual memory handover into a Top-Layer native Popover (`popover="auto"`) with CSS Anchor Positioning + mobile/WebKit JS clamp fallback and a scrollable model list keeping the context meter pinned.
  - Added a lightweight vertical engine dropdown directly beneath the Calico wordmark inside the header popover (scales cleanly from 2 to 10+ installed engines; static text when `≤1` engine) with a preview-before-confirm handover guard, full keyboard navigation, and an exactly co-located header/popover thinking ring (static under `prefers-reduced-motion`).
- **Sidebar Collapsed-Boot TDZ White-Screen Fix (`web/app.js`, `internal/calico/tdz_boot_regression_test.go`, `docs/demo/`)**:
  - Hoisted `NOTES_WIDE_MIN`, `isWideNotesViewport`, and `currentColW` ahead of the synchronous `calico.sideCollapsed=true` boot restoration path, eliminating the startup `ReferenceError: Cannot access 'currentColW' before initialization` white screen in persisted collapsed-sidebar sessions (locked by a multi-width Node VM regression matrix).
- **Calico's Pals Upgrades: Pending Inline Rename, Readable Default Hub Name, Card Bio & Per-Peer Notes, Light Banner & Popover Exit Fix (`web/{app.js,app.css,i18n.js}`, `internal/calico/{peer.go,peer_api.go,peer_default_name.go,db.go,cli.go,feishu_card_sanitize.go,peer_rename_test.go,default_hub_name_test.go,feishu_card_sanitize_test.go,v0324_peer_rename_polish_test.go,v0325_peer_bio_note_test.go,v0325_web_peer_bio_note_test.go}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Added borderless inline rename and note editing on both pending approval cards and added pal rows (with synchronous cross-cell editor flush and IME/Safari guards so clicking Approve or switching cells never loses edits), plus an optional one-line card `bio` (≤80 runes, carried in the invite/pair handshake to seed the remote peer's initial note) and local per-peer `note` (≤120 runes), backed by new `calico peer rename` / `calico peer note` / `calico peer config --bio` / `calico peer approve --note` CLI commands.
  - Replaced cold hostnames with a human-readable first-time default Hub nickname (`git user.name` → OS real name → cleaned login name → trimmed hostname, filtering generic placeholder names), softened `.peer-req-bar` into a restrained neutral strip, omitted bare peer addresses from pal-request alerts while sanitizing bare IPv6 endpoints on Feishu cards, and added a synchronous close-pin guard (`pinPopoverForClose` / `guardPopoverClosePin`) so anchored popovers fade out in place instead of jumping to `(0, 0)`.
- **Notification Channel Deduplication (`web/{app.js,i18n.js}`, `internal/calico/notify_dedup_test.go`, `docs/demo/`)**:
  - Removed duplicate `notify_lark` and `notify_webhook` controls from Settings while passing persisted channel fields through Settings autosave so saves never wipe configured channels; consolidated both channels under Automation → Integrations (advanced) with a direct jump link from Settings and a Feishu-bot fallback hint when Feishu is connected.
- **Decision Receipt Single-Play Animation, Balanced 240px Option Capsules & Cleaner Quota Triggers (`web/{index.html,app.js,app.css,quota.js,quota.css}`, `internal/calico/{opt_click_jitter_test.go,quota_test.go}`, `docs/demo/`)**:
  - Eliminated double receipt entrance/checkmark animation on option clicks via a bounded `receiptAnimSeen` tracker and in-place `patchReplyReceiptInPlace` reconciliation (preserving node identity and `<details open>` without out-of-band class mutations).
  - Capped `.reply-opt` capsules at `max-inline-size: min(100%, 240px)` with `text-wrap: balance`, and removed redundant `#nav-quota-dot` / `#rail-quota-dot` corner dots already encoded by the quota ring.
- **Root-Relative Image Extraction Filter, Claude `<pasted_content>` Unwrap & Probe-First `/join` Invite Page (`web/app.js`, `internal/calico/{chat.go,chat_test.go,inline_image_gallery_test.go,join_page_test.go,v033_join_card_test.go}`, `docs/join/index.html`, `docs/demo/`)**:
  - Excluded single-segment root-relative web routes (e.g., `/icon.svg`, `/logo.png`) from automatic local-image gallery extraction (`isLocalDiskPathToken`) so code mentions no longer render broken image tiles while multi-segment and `~/` local paths keep working.
  - Unwrapped `<pasted_content ...>...</pasted_content>` envelopes before `noise()` filtering in `chat.go` so Claude Code worker drawers display Calico task briefs and follow-up sends reliably.
  - Upgraded the static `/join` invite page to run concurrent 700ms loopback probes (`127.0.0.1:17788` / `127.0.0.1:7788`) before launching locally and show a bilingual, theme-adaptive in-place guide (install command, custom/remote address, direct fallback) on miss instead of hitting browser connection-refused dead links.

### Client / API Changes

- **`GET /api/super/onboarding` (new, auth required, additive)**:
  - Returns fast PATH-only Style A onboarding state: `{clis: [{id, name, bin, kind?, router, recommended, install_cmd, installed, path?, version?}], engines: [{kind, label, bin, installed}], current, model?, error?, scanned_at}`.
- **`POST /api/super/onboarding/detect` (new, auth required, additive)**:
  - Runs a serialized full rescan (login-shell binary resolution + bounded `--version` probes) and returns the same onboarding payload shape as `GET /api/super/onboarding`.
- **`GET /api/super` (`router` / `routerView`, additive, backward compatible)**:
  - Adds optional `error` (`routerView.Error *RouterErrorView`, omitted when healthy): `{code, kind?, detail?, at?, retries?}` with stable `code` values `not_installed | auth | rate | quota | network | launch_failed | unknown`, cleared on healthy launch/reply, restart, confirmed engine switch, or settings engine/model update.
  - Adds optional integer fields `context_used` and `context_window` (`omitempty`) carrying exact transcript token usage.
- **`GET /api/super/engines` (new, auth required, additive)**:
  - Returns `{"engines": [{"kind", "label", "bin?", "installed"}], "current"}` listing installed router-capable engines in fixed order (`claude`, `codex`, `antigravity`).
- **`POST /api/super/router/engine` (new, auth required, additive)**:
  - Accepts `{"kind", "model", "effort", "confirm"}`. Same-engine updates return HTTP `200` (`{"ok": true, "settings": ..., "kind", "current", "switched": false, "mode": "model"}`); cross-engine switches return HTTP `202` (`"mode": "restart"` or `"mode": "handover"` with `"pct"`). Structured error codes: `400 invalid_engine | engine_not_installed`, `409 confirm_required | handover_in_progress | router_busy`, `503 hub_updating | router_down`.
- **`POST /api/super/handover` (new, auth required, additive)**:
  - Triggers an immediate manual memory handover: HTTP `202 {"ok": true, "pct": <int>}`, or structured errors `409 handover_in_progress | router_busy`, `503 hub_updating | router_down`, `502 handover_failed`.
- **Calico's Pals API, DB Schema & CLI (additive, with stricter rename validation)**:
  - Automatic idempotent SQLite migration adds `peers.note TEXT NOT NULL DEFAULT ''`; `GET /api/super/peers` adds `hub_bio` and per-peer `note`; `POST /api/super/peers/settings` adds optional `bio` (`*string`, ≤80 runes; absent preserves, `""` clears) and returns `hub_bio`.
  - `PATCH /api/super/peers/{id}` tightens `name` validation (blank or >40-rune names now return HTTP `400` instead of silent no-op/truncation) and adds optional `note` (`*string`, ≤120 runes); `POST /api/super/peers/{id}/approve` adds optional `note` (`*string`, ≤120 runes) alongside `name`.
  - Invite/pair handshake adds optional `hub_bio` (compact v2 key `b`) to seed initial peer notes compatibly; peer-request notifications and Feishu approval cards omit remote peer addresses and sanitize bare IPv6 endpoints.
  - CLI adds `calico peer rename <peer_id> <new_name>`, `calico peer note <peer_id> "<note>"`, `calico peer config --bio "<text>"`, and `calico peer approve --note "<text>"`; `calico peer ls` appends non-empty notes.
- **Web boot watchdog (web-only, additive)**:
  - Inline ~3.5s watchdog in `web/index.html` exposes `window.__calicoBootWatchdog.cancel()` and renders `#boot-watchdog` / `#boot-watchdog-reload` if the main bundle fails to boot.
- **Breaking changes**: None (no breaking SSE event, storage, or agent `kind` changes; note stricter HTTP `400` validation for blank or >40-rune `name` on `PATCH /api/super/peers/{id}`).

---

## v0.3.23 (2026-11-30)

### Highlights

- **All-Viewport Drawer Return Stack & Multi-Repo Relative Path Resolution (`web/{app.js,app.css}`, `internal/calico/{file_resolve.go,files.go,server.go,file_resolve_test.go,mobile_drawer_return_stack_test.go}`, `docs/demo/`)**:
  - Enabled the in-memory right-drawer return stack (`notes < thread < worker`) and top-bar `←` back button unconditionally across desktop, iPad landscape, and mobile viewports (keeping `history.pushState`/`popstate` sync scoped to `≤1000px` so desktop browser Back keeps its existing routing), preserving scroll positions across multi-hop chains (including `Worker → A → B → A → Worker`) and keeping the return button visible on 404/ambiguity preview pages.
  - Added a bounded one-level non-hidden subdirectory fallback on `GET /api/file` when a repo-relative path (`cwd` + `rel`) misses at the workspace root: a single unique match is served transparently with `X-Calico-Resolved-Path`, while multiple matches return HTTP `404` with a tilde-formatted `candidates` list surfaced in the preview UI instead of guessing (rejecting traversal, symlinks, dot-dirs, and control bytes; forwarding `cwd`/`rel` and the resolved header across remote-node proxies).
- **Topic & Decision-Card Splitting for Consecutive Calico Replies (`web/{app.js,app.css}`, `internal/calico/msg_group_sep_ui_test.go`, `docs/demo/`)**:
  - Replaced coarse continuation grouping with a boundary classifier (`calicoGroupBoundary`) that splits consecutive Calico messages into standalone rows (with avatar restored) whenever the later row has a quote bar, reply anchors differ, either row carries a decision card (`--opt`/`--check`), the previous row has a thread-entry pill, or the gap exceeds 10 minutes.
  - Expanded same-group continuation spacing to `22px` (distinct from intra-message paragraph gaps) with a restrained, theme-adaptive hairline divider.
- **Plain Task-First Worker Briefs (`internal/calico/{super.go,agy.go,external.go,prompts_audit_test.go,worker_brief_wrap_test.go}`, `web/app.js`, `docs/demo/`)**:
  - Removed the fake `system · from calico` envelope and `"You are worker …, managed by Calico"` role-override wrapper from Worker initial task prompts so model safety classifiers do not misidentify dispatched tasks as unauthenticated indirect instructions; initial briefs now lead with the task body followed by a plain `Local collaboration notes` footer (`calico report`, `BLOCKED`, `[calico]` follow-up convention), while later follow-ups use a lightweight `[calico]` + `#id · time` header.
  - Preserved exact Router `"[calico] N new event(s)"` batch formatting and retained legacy transcript parsers/regexes for existing sessions on disk.
- **iPad Landscape Sidebar Unfreeze & Stale `inert`/Scrim Cleanup (`web/{app.js,app.css,quota.js,quota.css}`, `internal/calico/{ipad_sidebar_overlay_kb_test.go,quota_test.go}`, `docs/demo/`)**:
  - Reconciled docked sidebar state from CSS `matchMedia` across rotation, resize, `pageshow`, `visibilitychange`, route changes, and drawer close so `#side-full` is never stranded with `inert=true` in iPad landscape (`>1000px`).
  - Downgraded `.side-full`/`.side-rail` from `contain: layout style paint` to `contain: layout style` to prevent WebKit sidebar scroll freezing, isolated `.side-scroll` touch scrolling, and added responsive hard-disable guards for orphaned sidebar, drawer, and quota scrims.
- **Calico's Pals `default_mode` Sync, CLI 40-Rune Validation & Error Feedback (`web/{app.js,i18n.js}`, `internal/calico/{cli.go,peer.go,peer_test.go,v0323_peer_default_mode_sync_test.go}`, `docs/demo/`)**:
  - Seeded and re-synced the Pals card `default_mode` from `GET /api/super/peers` without sending a hardcoded mode override on card open/refresh, preventing Web UI visits from clobbering CLI-configured modes.
  - Enforced the shared 40-rune limit (`peerHubNameMaxRunes = 40`, matching Web UI `maxlength="40"`) in `calico peer config --name` with a clear error message instead of silent truncation, and rolled back optimistic mode switches with explicit error/retry toasts when saving settings or refreshing the card fails.
- **Multi-Signal Chinese Auto-Detection (`web/i18n.js`, `docs/demo/i18n.js`, `internal/calico/i18n_test.go`)**:
  - Updated `detectSystemLang()` to inspect `navigator.language`, all `navigator.languages` entries, and `Intl.DateTimeFormat().resolvedOptions().locale`, fixing Chinese-OS users with English-first browser locale lists being switched to English automatically while keeping explicit `calico.lang` preferences authoritative.

### Client / API Changes

- **`GET /api/file` (additive, backward compatible)**:
  - Accepts optional `cwd` and `rel` query parameters to trigger bounded one-level non-hidden subdirectory resolution when direct `<cwd>/<rel>` lookup misses (also forwarded when proxying across remote nodes).
  - Adds response header `X-Calico-Resolved-Path` (URL path-escaped absolute path, exposed in `Access-Control-Expose-Headers` and forwarded on remote-node file proxy responses) when a unique subdirectory fallback hit is served.
  - On multi-repository ambiguity (more than one subdirectory matches), returns HTTP `404` JSON with an added `candidates` string array (tilde-abbreviated matching paths) alongside `error`.
- **CLI `calico peer config --name` (validation tightening, backward compatible for valid ≤40-rune names)**:
  - Rejects `--name` values exceeding 40 runes with a descriptive error instead of silently truncating them, matching the Web UI input cap (`maxlength="40"`).
- **Worker initial prompt & follow-up delivery format (internal prompt delivery change, backward compatible with stored transcripts)**:
  - Initial Worker briefs are now delivered directly as `<task>\n\nLocal collaboration notes for worker "<name>" (thread <thread>): ...` without the `[calico]` `system · from calico` wrapper or `"You are worker ..."` preamble; subsequent Worker follow-ups use `[calico] Follow-up for this task` + `#<id> · <HH:MM>` without `source`/`from` metadata. Router batch envelopes are unchanged, and transcript parsers retain legacy pattern support.
- **Breaking changes**: None (no breaking HTTP API, SSE event, JSON schema, or agent `kind` changes).

---

## v0.3.22 (2026-11-30)

### Highlights

- **Modal `<dialog>` Top-Layer Popovers & Zero-Offset Dropdowns (`web/{app.css,app.js}`, `docs/demo/{app.css,app.js}`, `internal/calico/dialog_popover_offset_test.go`)**:
  - Settled open-state `<dialog>` modals (`dialog.sheet`, `dialog.mem-io-sheet`, `dialog.tm-sheet`, `dialog.int-sheet`, `dialog.lightbox`) to `transform: none` and `contain: style` while preserving GPU entry/exit transitions, stopping open dialogs from creating a local containing block for fixed descendants (fixes #7).
  - Promoted `.dir-pop`/`.dir-back` and `.pick-pop`/`.pick-back` into the native browser Top Layer via `popover="manual"` (with non-popover fallback) inside `dialog[open]` so directory pickers and select menus across all modals stay unclipped by `overflow: hidden` and aligned to their anchors; added `positionPick()` alongside `positionDirPop()` for scroll/resize/visualViewport/transition tracking with upward flip and out-of-view auto-close, and guarded capture-phase `Escape`/`cancel` so closing a dropdown never dismisses its parent dialog.
  - Replaced `scrollIntoView({ block: 'nearest' })` in `openPick()` with direct `pickPop.scrollTop` positioning so opening custom selects inside modal dialogs never scrolls the parent dialog or triggers outside-scroll dismissal (thanks to `@Tdcle` for reporting #7 and contributing this improvement in PR #8).
- **Calico's Pals CLI Controls, Persisted `default_mode` & `ROUTER.md` Self-Setup Guidance (`internal/calico/{peer.go,peer_api.go,cli.go,main.go,peer_test.go}`, `docs/llms.txt`)**:
  - Added `calico peer enable`, `calico peer disable`, `calico peer config [--enable|--disable] [--name "..."] [--mode advise|notify|propose]`, and `calico peer --help`, backed by persisted `default_mode` (`peer_card_mode` in SQLite `kv`).
  - Updated default `ROUTER.md` (and `docs/llms.txt`) with conversational Calico's Pals introduction/configuration guidance (distinguishing read/setup commands from explicit-confirmation pairing and messaging actions) plus a compact 1-line hub self-admin CLI help index (`pair`, `update --check`, `memory export|import`, `hook`).
- **Feishu Concurrent Quoted-Image Deduplication (`internal/calico/{feishu_ws.go,integration.go,feishu_ws_test.go}`)**:
  - Registered inbound Feishu `message_id`s in-flight (`inFlightMsgs`/`parentWaiters`) before media download and quote resolution so back-to-back or out-of-order forwarded images with follow-up comments wait for parent ingestion and link natively instead of re-downloading and duplicating the same image attachment.
  - Added `HumanEvent.OnEntry` and cached inbound attachment metadata (`feishuInboundEntry`) so quoted local attachments deduplicate cleanly across concurrent message bursts.
- **Stop Auto-Linking Bare Filenames Without `/` (`web/app.js`, `docs/demo/app.js`, `internal/calico/{md_render_test.go,compact_path_chip_test.go,md_preview_nav_test.go}`)**:
  - Removed the bare-filename (`SINGLE_FILE_EXT_RE`) fallback in `parseInlineCodePath` and `parseFileLineRef` across both main chat and Markdown file preview so prose mentions like `` `README.md` `` are no longer misclassified as clickable file chips, while keeping explicit Markdown links and slash-containing relative/absolute paths clickable.

### Client / API Changes

- **`GET /api/super/peers` (additive, backward compatible)**:
  - Adds top-level `default_mode` (`"advise" | "notify" | "propose"`) reflecting the hub's persisted default inbound handling mode.
- **`POST /api/super/peers/settings` (additive, backward compatible)**:
  - Accepts optional `default_mode` (or alias `mode`; returns HTTP `400` on invalid values or conflicting `default_mode` and `mode`) and persists it to SQLite (`peer_card_mode`).
  - Adds `hub_id` and `default_mode` to the `200 OK` response alongside existing `ok`, `hub_name`, `enabled`, and `summary`.
- **CLI & Router prompt (additive, backward compatible)**:
  - Adds `calico peer enable`, `calico peer disable`, `calico peer config [--enable|--disable] [--name "..."] [--mode advise|notify|propose]`, and `calico peer --help`.
  - Updates default `ROUTER.md` with Calico's Pals conversational setup guidance and a 1-line hub self-admin CLI index.
- **Breaking changes**: None (no breaking HTTP API, SSE event, JSON schema, or agent `kind` changes).

---

## v0.3.21 (2026-11-29)

### Highlights

- **Markdown Preview Relative Link Resolution & Multi-Level Back Stack (`web/{app.js,app.css,i18n.js}`, `internal/calico/md_preview_nav_test.go`, `docs/demo/`)**:
  - Resolved relative Markdown links (`./foo.md`, `../bar.md`, `sub/baz.md#L10`, `file:///abs/path.md`, URL-encoded paths, inline path chips, and relative images) against `dirname(currentPath)` with safe root-boundary normalization (blocking traversal past `/` or `~`, non-file schemes, and encoded separator smuggling), plus ordered workspace/ancestor/cwd/home fallback candidates for bare relative paths while keeping explicit `./` and `../` strict.
  - Added a multi-level preview navigation stack (`fileNavStack`) on desktop and mobile with a top-left back arrow (`#fv-return.is-file-nav`), scroll position restoration across multi-hop preview chains, mobile history integration, outer fallback to Notes/Thread drawer return stacks, and preserved preview history with one-click back on 404/invalid paths.
- **Pals v2 Protocol, Safe Notify Notes, Gentle Feishu `fyi` & Topic Threading (`internal/calico/{peer.go,super.go,feishu_ws.go,cli.go,memory.go,store.go,peer_test.go,feishu_ws_test.go}`, `web/{app.js,i18n.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Upgraded Peer Hub to `protocol_ver = 2` (backward compatible with v1 peers), converging message kinds onto `ask | assist | fyi | reply | ack` (normalizing legacy `handoff` to `assist` with automatic fallback to v1 peers), streamlining `kind × mode` guardrails, and silencing Feishu pushes for `ack`.
  - Fixed `notify` reception mode to emit sanitized, zero-token visible main-chat notes (`Entry.tone = "peer-note"`, HTML/script/Markdown neutralized, auto-folded in `<details>` over 260 runes, tagged as untrusted notes in `memory/messages.md`), suppressed `<at>` mentions on Feishu cards for `fyi` triggers while keeping interactive options, and linked multi-turn `peer:<id>:<topic>` turns into the same topic drawer while excluding `peer:` / `peer-req:` refs from worker lists.
- **Default Prompt & CLI Reliability Fixes + 32% Leaner `ROUTER.md` (`internal/calico/{cli.go,super.go,superapi.go,dream.go,briefing.go,gitforge.go,feishu_ws.go,memory.go,peer.go,prompts_audit_test.go}`, `web/app.js`)**:
  - Fixed `timer add` flag order and added `reorderKnownFlagsFirst` across `timer add`, `reply`, `spawn`, `feishu reply`, and `forge comment` so trailing flags after positional text are never swallowed; hoisted GitForge and Feishu feedback guardrails ahead of long context and raised worker brief spill threshold to 6,000 runes while preserving the trailing protocol footer.
  - Genericized built-in templates by removing 3 non-generic leftovers, injected effective permission mode (`bypass` vs `ask-before-tool`) and full default worker settings (`machine`/`model`/`effort`), kept unattended `dream` runs from blocking on approval prompts when `AskPermissions=true`, avoided double-loading `ROUTER.md`, trimmed rendered `ROUTER.md` by 32.4%, excluded fenced rich visual blocks and `<details>` bodies from `replyLen()` warnings, and added explicit `Attention:` / `待关注：` markers in morning briefings to avoid routine-cleanup false alerts.
- **Compact Inline File Path Chips & `--file` Card Preference (`web/{app.css,app.js}`, `internal/calico/{cli.go,compact_path_chip_test.go,md_render_test.go}`, `docs/demo/`)**:
  - Rendered long absolute inline file paths as single-line compact chips showing short filenames (with a muted 1-level parent directory hint for generic filenames such as `DESIGN.md`, `README.md`, `SKILL.md`, and `index.html`), preserving the full path in `data-path`, hover `title`, and preview header while keeping short/relative paths and fenced code blocks verbatim; updated default `ROUTER.md` guidance to prefer `--file PATH` cards over long inline paths.
- **Bridge Concurrency Hardening, AI Setup Prompts, AI Install Docs & Pending Tab/PWA Badge (`internal/calico/{acp_bridge.go,pi_rpc_bridge.go,bridge_common.go,cursor_bridge_test.go,pi_rpc_bridge_test.go}`, `web/{app.js,app.css,i18n.js}`, `docs/{llms.txt,index.html,demo/}`, `SECURITY.md`, `README.md`, `README.zh-CN.md`)**:
  - Serialized interactive permission/extension dialogs (`permMu`/`dialogMu`) and Herdr socket sequence reporting (`reportMu`) across ACP and Pi RPC bridges, guarding `"working"` state reports so concurrent or late tool events cannot clobber blocked or idle states.
  - Upgraded the Custom Git CLI integration card into a guided `#int-modal` with collapsible `CLIProviderSpec` schema and a one-click AI setup & self-test prompt, added a secondary "Copy AI prompt" action for local script webhooks, and updated outdated machine-pairing copy to match the prebuilt `install.sh` one-liner.
  - Added `docs/llms.txt`, `SECURITY.md` (declaring official sources and no native Windows `.exe`), an "Ask AI" homepage install tab, and AI install protocol guidance in both READMEs; updated browser `document.title` (`(N) Calico`) and progressive PWA `navigator.setAppBadge()` / `clearAppBadge()` to reflect pending decisions alongside blocked terminals.
- **Mobile Quota Sheet Top-Layer Click-Through Fix (`web/{index.html,quota.css,quota.js}`, `internal/calico/quota_test.go`, `docs/demo/`)**:
  - Added a dedicated top-layer `#quota-scrim` (`popover="manual"`) beneath `#quota-popover.is-sheet` on mobile viewports with pure-GPU opacity transitions (zero `backdrop-filter` blur, zero forced layout reads during drag-to-dismiss) and three-layer touch/pointer/ghost-click shielding so tapping outside the quota sheet never passes through to underlying chat or sidebar controls.

### Client / API Changes

- **Peer Hub protocol upgraded to `protocol_ver = 2` (additive, backward compatible with `1`)**:
  - `POST /api/peer/inbox` and `POST /api/super/peers/{id}/send` accept new `kind` values `assist` (legacy `handoff` normalized to `assist`) and `fyi` alongside `ask | reply | ack`, with automatic fallback to v1 peers.
  - `POST /api/peer/inbox` adds `delivery: "ack"` when handling `ack` frames.
  - `notify` reception mode writes sanitized main-thread entries with `Entry.tone = "peer-note"`.
- **CLI & reply length warning (additive, backward compatible)**:
  - CLI commands (`reply`, `spawn`, `timer add`, `feishu reply`, `forge comment`) now accept known flags placed after positional arguments.
  - `POST /api/super/reply` length warning excludes fenced rich blocks (`metrics`, `steps`, `mermaid`, `svg`, `html-card`) and `<details>` bodies.
- **Breaking changes**: None (no breaking HTTP API, SSE event, or agent `kind` changes).

---

## v0.3.20 (2026-11-29)

### Highlights

- **Silent In-Place Feishu Decision-Card Option Picks (`internal/calico/{feishu_ws.go,integration.go,super.go,feishu_ws_test.go}`)**:
  - Aligned Feishu card `pick_opt` clicks with Web UI in-place selection by stamping `DecisionPick` directly on the target decision entry without appending a standalone user bubble in the main thread, while persisting to SQLite, advancing the read cursor, and notifying SSE subscribers.
  - Bound originating Feishu chat/message context before emitting the trigger so follow-up replies route back reliably across both direct messages and group chats, and treated already-picked cards idempotently while preserving the chosen option summary.
- **Zero-CLS Frame-0 Worker Drawer Bottom Live Strip (`web/{app.css,app.js}`, `internal/calico/mobile_worker_drawer_jank_test.go`, `docs/demo/`)**:
  - Reserved the fixed `35px` `.wd-live.is-working` bottom strip on Frame 0 before mounting or pinning `#wd-thread` (using cached live status or default working text with zero forced reflows during mobile/tablet offscreen `.is-sheet-prep`), preserved the live cache across manual closes while the worker stays running, and skipped redundant layout reads when already mounted so live SSE ticks patch in place with `0px` upward jump across desktop, tablet, and mobile.
  - Kept `#wd-live` collapsed (`0px`) for idle, waiting, and ended workers and matched `.wd-peek-note` line-height to `.wd-interject-btn` (`26px` desktop / `32px` mobile / `36px` coarse pointer) so `#wd-peek-foot` height remains invariant across worker states.
- **Immediate Feishu Alerts for Incoming Pal Requests & Unified Copy (`internal/calico/{peer.go,super.go,peer_test.go,i18n_test.go}`, `web/i18n.js`, `docs/demo/`)**:
  - Added immediate Feishu interactive alert delivery for new incoming Pal requests (orange needs-action card with `<at>` push mention and direct link back to Calico) without waiting on the 20s batch timer or being suppressed by recent Web UI activity, while avoiding duplicate sends and keeping existing webhook channels intact.
  - Updated pushed Feishu Pal request cards in place to a grey resolved state (without `<at>`) once the owner approves, rejects, or revokes the request on Web UI, and unified Chinese/English Pal event and error copy (`好狗友` / `Pals`).

### Client / API Changes

- None (Feishu decision-card silent selection, immediate Pal request alert mirroring and in-place resolution, worker drawer Frame-0 layout stability, and copy alignment with synced static demo only; no HTTP API, SSE event, JSON schema, or agent `kind` changes).
- **Breaking changes**: None.

---

## v0.3.19 (2026-11-28)

### Highlights

- **Stacked Pointed-Ear Dogs Pals SVG Icon (`web/{index.html,app.js}`, `internal/calico/v0311_peer_modal_test.go`, `docs/demo/`)**:
  - Replaced all 5 Pals icon slots (`#nav-peers`, `#rail-peers`, and `INT_ICONS.peers` covering the desktop sidebar, narrow rail, mobile sidebar, Automation Integrations card, modal header, and empty state) with a crisp 24×24 thin-stroke stacked pointed-ear dogs silhouette SVG (with solid `currentColor` eye dot) tuned for 16px–20px legibility, and updated SVG regression tests to lock the new icon.
- **Improved Default `ROUTER.md` Rich-Text Block Guidance (`internal/calico/{cli.go,rich_visuals_test.go}`)**:
  - Refined the default `ROUTER.md` template (and its synced `AGENTS.md` / `GEMINI.md` / `CLAUDE.md` mirrors) with concise per-line syntax hints for fenced `metrics` KPI strips, `steps` timelines, 5-tier callouts (`> [!NOTE|TIP|IMPORTANT|WARNING|CAUTION]`), collapsible `<details>` blocks, Markdown tables, `mermaid`/`svg`/`html-card` (`--calico-*`), KaTeX math, code blocks, and `--file` inline image galleries / video cards / file cards, replacing discouraging phrasing with natural scenario-to-format guidance (+310 bytes net).

### Client / API Changes

- None (Web UI icon refresh, default `ROUTER.md` prompt guidance refinement, and synced static demo only; no HTTP API, SSE event, JSON schema, or agent `kind` changes).
- **Breaking changes**: None.

---

## v0.3.18 (2026-11-28)

### Highlights

- **iPad Landscape Keyboard Blank-Screen & Sidebar Scroll-Shift Fix (`web/{app.css,app.js}`, `internal/calico/ipad_sidebar_overlay_kb_test.go`, `docs/demo/`)**:
  - Locked `html` and `body` (`overflow: hidden; overflow: clip; overscroll-behavior: none`) and kept `>760px` `.app` strictly at `height: 100%` (`grid-template-rows: minmax(0, 100%)`), scoping `--side-full-h` exclusively to `.side` and `#side-full` so opening the iPadOS soft keyboard never pushes the sidebar behind the status bar or lifts `.side-foot` above the keyboard, while `≤1180px` `.side-drawer` and `≤1359px` `.notepane` keep their composers pinned above the keyboard.
  - Recomputed wide `--kb-top` and `--kb-inset` in `setVH()` against `#app`'s actual rendered height (`appH`), eliminating double-shrink blank screens when iPadOS shrinks `window.innerHeight` and accurately framing `#v-calico` and drawers when `visualViewport` pans, with `0` `:root --vh` writes and `0` forced reflows.
- **60 FPS iOS Safari Mobile Worker Drawer Opening (`web/{app.css,app.js}`, `internal/calico/{mobile_worker_drawer_jank_test.go,mobile_drawer_drag_fps_test.go,mobile_expand_anim_fps_test.go}`, `docs/demo/`)**:
  - Added a two-phase offscreen GPU layer prime (`.is-sheet-prep` → `rAF #1` → `rAF #2`) with pure CSS `transform`/`opacity` transitions (`340ms` mobile, `280ms` tablet) and `@starting-style` fallback so Frame 1 launches cleanly without initial frame skips or mid-flight drag-reversal glitches.
  - Added passive `pointerdown` early transcript prefetch (deduplicated in-flight fetch + `≤3ms` micro-slice tail Markdown prewarm) and immediate Frame-0 visible tail-window mounting (last 8 groups, write-only with zero sync reflows; rich hydration and older history backfill deferred until `transitionend`), eliminating blank-white skeleton ghosts, post-slide stalls, and 1-frame text pop-in, while restoring bottom scroll across `content-visibility: hidden` warm reopens.
- **Mobile Inline Calico Avatar Alignment (`web/app.css`, `internal/calico/{mobile_avatar_inline_test.go,rich_visuals_test.go}`, `docs/demo/`)**:
  - Unified `.say`, `.avatar`, `.event`, `.event:has(> .wstate)`, and `.working-row.say` onto shared `--say-av` / `--say-gap` custom properties (`26px + 12px` desktop/tablet, `22px + 8px` mobile `≤760px`) so the Calico avatar stays inline beside line 1 of assistant messages and consecutive replies retain clean spine alignment.
- **Real-Time GPU Attachment Upload Progress Bar (`web/{app.css,app.js,i18n.js}`, `scripts/demo/demo.js`, `internal/calico/upload_progress_test.go`, `docs/demo/`)**:
  - Upgraded attachment uploads across all 5 composers to `XMLHttpRequest` (`xhr.upload.onprogress`), patching attachment chips in-place with a 2px bottom pure-GPU `transform: scaleX()` progress bar (`0` forced reflow, `0` `innerHTML` rebuilds), `tabular-nums` percentage (`0%–99%` → processing → file size), mid-flight `×` cancellation via `xhr.abort()`, empty-send upload guard with wait toast, error retry recovery, and full light/dark + reduced-motion + zh/en i18n support.
- **Unified Inline Video Cards & Monochrome File Attachment Cards (`internal/calico/{files.go,files_test.go,hub.go,server.go,unified_attachment_cards_test.go}`, `web/{app.css,app.js,i18n.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Added native streaming video playback (`GET/HEAD /api/file?as=video`) for `.mp4`/`.m4v`/`.mov`/`.webm` (up to 100 MB) using `http.ServeContent` with HTTP `Range` (`206 Partial Content` / `416`), `Accept-Ranges: bytes`, `Content-Security-Policy: sandbox`, `X-File-Kind: video`, cross-machine node forwarding, implicit hub-to-node fallback, and expanded CORS headers.
  - Unified user and assistant video attachments into rounded inline video cards (Safari `playsinline`, `#t=0.001` first frame, lazy `IntersectionObserver`, `0`-CLS cached dimensions, graceful fallback to file cards) and unified generic non-image/non-HTML/non-video attachments into a single monochrome category-icon file card system detached cleanly from dark user bubbles (stripping 6-hex upload prefixes), plus inline video preview in `#file-view` / `#reader-view` and global `[data-open-file]` handling across drawers.
- **Direct Markdown Preview for Worker-Less Notebook Tasks (`internal/calico/{notebook.go,mobile_drawer_return_stack_test.go,v0292_ui_test.go}`, `web/app.js`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Emitted additive `tasks[].file_path` in `GET /api/super/notebook` (normalized with `~/` and guarded by `pathWithinDir`), allowing worker-less hollow-dot notebook tasks to open their `.md` file directly in `#file-view` while preserving the `< Notes` return stack.
- **Unified Pals Nose-Boop Dogs + Heart SVG Icon (`web/{index.html,app.js}`, `internal/calico/v0311_peer_modal_test.go`, `docs/demo/`)**:
  - Replaced all 5 Pals icon slots (`#nav-peers`, `#rail-peers`, and `INT_ICONS.peers` across the Integrations card, modal header, and empty state) with a unified 24×24 thin-stroke nose-boop dogs + heart SVG.
- **Test Reliability (`internal/calico/worker_gc_test.go`)**:
  - Replaced hardcoded `2026-11-28 12:00 UTC` timestamps with relative `time.Now()` so worker GC tests stay deterministic across wall-clock dates.

### Client / API Changes

- **`GET/HEAD /api/file?as=video` (additive)**:
  - Streams allowlisted video attachments (`.mp4`, `.m4v`, `.mov`, `.webm`; max 100 MB) with native HTTP `Range` (`206 Partial Content` / `416`), `Accept-Ranges: bytes`, `Content-Type: video/*`, `Content-Security-Policy: sandbox`, `X-File-Kind: video`, `X-File-Size`, and `X-File-Path`, including cross-machine remote node forwarding and hub-to-node fallback when `machine` is omitted.
  - `/api/*` CORS preflight and response headers now allow `HEAD` and `Range` and expose `Content-Range` and `Accept-Ranges`.
  - Existing `/api/file` default JSON, `?download=1`, `?as=html`, and `?as=image` modes are unchanged.
- **`GET /api/super/notebook` (additive, backward compatible)**:
  - Adds optional field `tasks[].file_path` (`string`, `omitempty`) containing the `~/`-normalized or absolute task Markdown path directly usable with `GET /api/file?path=...`; existing `tasks[].path` (`tasks/<slug>.md`) is unchanged.
- **Breaking changes**: None.

---

## v0.3.17 (2026-11-28)

### Highlights

- **Mobile Notes Right-Edge Clipping, iOS Text Inflation & Unified Sheet Typography (`web/app.css`, `internal/calico/mobile_notes_clip_test.go`, `docs/demo/`)**:
  - Set `-webkit-text-size-adjust: 100%` and `text-size-adjust: 100%` on `:root` and `html, body` to prevent iOS Safari automatic text inflation across Notes, File Preview, Thread Drawer, and main chat.
  - Constrained `.np-list`, `.np-th-list`, `.np-th-sublist`, and `.np-fold` CSS Grid tracks to `minmax(0, 1fr)` with `min-width: 0` on children so long titles and notes never overflow or clip at the right edge; enabled graceful 2-line clamping with `overflow-wrap: anywhere`, top-aligned bullets, and safe-area horizontal padding on mobile/tablet sheets (`≤1359px`).
  - Calibrated mobile (`≤760px`) drawer prose (`.filepane .fv-md`, `.threadpane .td-text` / `.td-text.msg`, `.workerpane .wd-thread .msg.assistant`) to `calc(var(--msg-fs-m, 15.5px) - 1px)` (`14.5px`) so user and assistant messages stay symmetric and proportional to main chat.
- **Notebook "Today's Files" & Cross-Message Lightbox Image Streams (`web/app.js`, `internal/calico/inline_image_gallery_test.go`, `docs/demo/`)**:
  - Connected clicking any image in `#np-files-list` ("Today's Files" in both desktop panel and mobile sheet) to open Lightbox over all image artifacts in display order (deduplicating by path while non-image files continue opening `#file-view`).
  - Upgraded `collectGallery()` to collect all images chronologically per enclosing stream container (`#super-thread`, `#td-list`, `#wd-thread`/`#thread`/`#x-thread`) — covering user uploads, inline `--file` galleries including `+N` hidden items, and Markdown images (`.md-img-btn`) — targeting the exact clicked DOM node while preserving non-wrapping rubber-band bounds and lazy per-slide loading.
- **iPad Landscape Docked Sidebar, Locked Base Height, Zero-Flash Keyboard & Rotation Scroll Anchoring (`web/{app.css,app.js}`, `internal/calico/ipad_sidebar_overlay_kb_test.go`, `docs/demo/`)**:
  - Scoped pure-GPU `54px`-rail overlay sidebar mode strictly to tablet portrait (`761–1000px`), restoring the docked expanded sidebar on iPad landscape (`>1000px`, same 1px flat plane, zero shadow, manual collapse/expand) while preserving coarse-pointer 44px hit-target extensions.
  - Locked `#app`, `.side`, `#side-full`, and drawers to the full keyboard-closed baseline height via non-inheriting `@property --side-full-h` (`<length-percentage>`) on touch wide screens so `.side-foot`/`.sr-foot` never lift, `--kb-inset` stays monotonic across staggered iPadOS `innerHeight`/`visualViewport` frames, and `:root --vh` performs `0` writes on keyboard open/dismiss.
  - Downgraded active `#v-calico` from `contain: strict` to `contain: layout style` (keeping `contain: strict` on `#v-calico.is-parked`), removed `>760px` `position: fixed; inset: 0` on `.app`, moved `window.scrollY` reads into Phase 1 (zero forced reflow), and anchored both bottom-pinned (`dist ≤ 1px`) and mid-history scroll positions across iPad landscape ↔ portrait rotations.
- **60 FPS Mobile Worker Drawer Slide-In & Zero-Twitch Streaming (`web/{app.css,app.js}`, `internal/calico/mobile_worker_drawer_jank_test.go`, `docs/demo/`)**:
  - Removed `content-visibility: auto` from `#wd-thread` rows (keeping per-row `contain: layout style`) and raised the mobile progressive chunking threshold so standard worker transcripts mount cleanly without 300–460px height-mismatch scroll jumps on open or upward scroll.
  - Locked `.wd-live.is-working` to a fixed `35px` single-line ellipsis strip patched in place (`textContent`) and kept mounted across transient empty tail ticks so `#wd-thread.clientHeight` never pumps during live SSE streaming.
  - Deferred initial xterm mount until after the opening slide finishes with immediate precomputed mobile font/cell metrics, guarded `ResizeObserver` with `≥2px` delta and slide-animation checks, short-circuited identical `#wd-log` frames, disabled competing CSS transitions/ambient animations during `.is-sheet-opening`, flushed pending `rootVHSyncTimer` before unhiding all three mobile drawers, deferred background live updates/RO during slides, and prewarmed uncached assistant Markdown purely in JS (`≤4ms` micro-slices).

### Client / API Changes

- None (Web UI layout, Lightbox image streams, iPad/mobile ergonomics, rendering stability, and test-suite improvements with synced static demo only; no HTTP API, SSE event, JSON schema, or agent `kind` changes).
- **Breaking changes**: None.

---

## v0.3.16 (2026-11-28)

### Highlights

- **Lightbox Boundary No-Wrap & Rubber-Band Damping (`web/{app.css,app.js}`, `internal/calico/inline_image_gallery_test.go`, `docs/demo/`)**:
  - Removed modulo wrap-around at gallery ends in `showLbSlide()` and clamped initial indices in `openLightbox()`.
  - Added pure-GPU `0.25×` horizontal rubber-band resistance (clamped to `±48px`) when swiping past the first or last slide with clean snap-back on release, disabled and softly dimmed boundary Prev/Next arrows (absorbing clicks so disabled arrows never dismiss the Lightbox), and stopped `ArrowLeft`/`ArrowRight` navigation at gallery ends.
- **Quota Popover Click-Toggle Race Fix (`web/quota.js`, `internal/calico/quota_test.go`, `docs/demo/`)**:
  - Tracked close intent on `pointerdown` for `#nav-quota` and `#rail-quota` so native `popover="auto"` light-dismiss before `click` no longer triggers an immediate flash-reopen.
  - Preserved keyboard `Enter`/`Space` toggling, cross-trigger anchor switching, outside light-dismiss, and cleared pending close state on outside `pointerup`, `pointercancel`, `keydown`, and `window.blur` (with frozen `Date.now()` determinism in `TestWebQuotaBadgeContracts`).
- **Inline Supplement Input Synchronous Keyboard Focus & Zero-Teardown Preservation (`web/{app.css,app.js}`, `internal/calico/{inline_reply_kb_focus_test.go,chat_render_perf_test.go}`, `docs/demo/`)**:
  - Focused `[data-inline-input]` synchronously inside the `click` gesture handler for iOS/iPadOS Safari keyboard activation, attached `trackIME` and `bindCompositionGuard` immediately, and revealed/updated `.decision-wrap` in place via `patchDecisionWrapInPlace()` with zero `<textarea>` teardown or blur across live SSE rerenders.
  - Isolated soft-keyboard viewport shrink in `setVH()` and scroller `ResizeObserver`s so active inline scrollers are never yanked to bottom, recovered accidental WebKit void-target focus drops during shrink, aligned inline cards cleanly via top+bottom `ensureInlineCardVisible()` + `scroll-padding-block: 16px 24px`, and prevented `#thread-drawer` inline taps from dismissing the drawer or stealing focus.
- **Outside Rich Micro-Actions, KPI/Mermaid/KaTeX Clarity & Default Code Soft-Wrap (`web/{app.css,app.js}`, `internal/calico/{rich_blocks_test.go,rich_visuals_test.go}`, `docs/demo/`)**:
  - Unified frameless outside top-right micro-actions for Markdown tables, `html-card`, Mermaid, and SVG across desktop and touch so headers, iframes, diagrams, and preceding headings are never overlapped (transparent, zero `backdrop-filter`, zero reflow).
  - Normalized KPI `.md-metric-val` font-weight from synthetic `650` to standard `600` with AA+ contrast, upgraded Mermaid native SVG text to `14px` / `500` weight with a `0.93` readable scale floor (`0` `<foreignObject>`), restored crisp KaTeX optical scaling (`1.18em` inline / `1.24em` display) with solid fraction rules, and enabled default soft-wrapping (`pre-wrap` with hanging diff `+`/`−` indentation) for code and diff blocks across all viewports.
- **Pure-GPU iPad/Tablet Overlay Sidebar & Zero-Flash Keyboard Isolation (`web/{index.html,app.css,app.js}`, `internal/calico/ipad_sidebar_overlay_kb_test.go`, `docs/demo/`)**:
  - Kept a permanent `54px` icon rail on tablet portrait (`761–1000px`) and touch wide screens (`>760px` coarse/no-hover) while sliding `.side-full` out as a pure-GPU `translate3d` overlay with a lightweight `.side-scrim` (zero `backdrop-filter`, `0px` main/drawer width change, zero layout reflow), aligning `[data-toggle-side]` and `Cmd/Ctrl+\` with `≤760px` so tablet portrait collapses/expands cleanly.
  - Kept `#app` and `.side` pinned at full viewport height on `>760px` and applied non-inheriting `@property --kb-inset` / `--kb-top` atomically only to `.main`, `#v-calico`, and right drawers/notes — preventing `.side-foot` from lifting on keyboard open and eliminating `:root --vh` full-screen flash on keyboard dismiss.

### Client / API Changes

- None (Web UI interaction, rendering, layout, and test-suite improvements with synced static demo only; no HTTP API, SSE event, JSON schema, or agent `kind` changes).
- **Breaking changes**: None.

---

## v0.3.15 (2026-11-28)

### Highlights

- **Inline `--file` Image Galleries & Touch-Hardened Lightbox (`web/{app.css,app.js,i18n.js}`, `internal/calico/inline_image_gallery_test.go`, `docs/demo/`)**:
  - Rendered explicit `--file` image attachments directly beneath Calico replies as a frameless `.file-gallery` while keeping non-image documents as clean file chips and `.html` files as sandboxed cards (with prose path deduplication and automatic fallback to clean file chips on fetch/decode error).
  - Styled single images with natural aspect-ratio preservation (capped at `380px` desktop / `320px` mobile without cropping) and 2–4+ images as a compact 2-column grid with `object-position: top center` for screenshots and a lightweight `+N` badge on tile 4 when >4 images are attached (forwarding all images to the fullscreen Lightbox).
  - Hardened fullscreen Lightbox horizontal touch swipe (`touch-action: none` + live GPU drag feedback) and mobile/tablet safe-area insets.
- **Frameless 5-Tier Callouts, Safe `<details>` & Live `html-card` Theme Passthrough (`web/{app.css,app.js,i18n.js}`, `internal/calico/{cli.go,chat_render_perf_test.go,rich_visuals_test.go}`, `scripts/demo/bench-pagination.html`, `docs/demo/`)**:
  - Added full 5-tier GitHub/Obsidian callouts (`> [!NOTE]`, `[!TIP]`, `[!IMPORTANT]`, `[!WARNING]`, `[!CAUTION]`, case-insensitive, optional custom title) with full block Markdown parsing inside callout bodies and frameless 2px semantic left accents.
  - Upgraded native `<details>`/`<summary>` disclosures under a strict attribute whitelist (blocking inline event/tag XSS), GPU-only `transform: rotate(90deg)` chevron + `fold-reveal` animation, hairline expanded guide, and lazy inner hydration.
  - Injected `<html data-theme="light|dark">`, `color-scheme`, standard `--calico-*` CSS variables, and a zero-specificity transparent body fallback into sandboxed `html-card` and drawer `.fv-html-sandbox` iframes, with live `postMessage({ type: "calico-theme", theme })` syncing on theme toggles without rebuilding iframes.
- **KPI Metrics Strip, Stepper Timeline, Entity Pills, SVG Task Lists & Inline Micro-Expressions (`web/{app.css,app.js,i18n.js}`, `internal/calico/{cli.go,rich_blocks_test.go}`, `docs/demo/`)**:
  - Added frameless `metrics` KPI strips (`Label | Value | Delta` and `Label: Value`, equal-width desktop columns and responsive 2-column mobile grid) and `steps` stepper timelines (`[x]` done, `[~]`/`[*]` active with GPU-only breathing halo, `[!]` error, `[ ]` pending).
  - Added compact monochrome entity pills for GitHub/GitLab PR/MR, Issue, and Release URLs plus clickable `path/to/file.ext:line` references opening directly in Calico's file drawer.
  - Replaced browser checkboxes in GFM task lists with custom rounded-square SVG checkboxes across nested depths, added safe attribute-free `<kbd>` keycaps and soft `==highlight==` marks (strictly protecting code blocks, inline code, math, URLs, and XSS payloads), and concisely updated default `ROUTER.md` guidance.
- **60 FPS Mobile Drawer/Expand Motion & Zero-Twitch Docked Drawers (`web/{app.css,app.js}`, `internal/calico/mobile_expand_anim_fps_test.go`, `docs/demo/`)**:
  - Eliminated mobile Worker drawer warm-reopen jank via `content-visibility: hidden` cache preservation, deferred mid-slide transcript mounts, raw-message fingerprint short-circuiting, lazy collapsed `.toolrun-body` hydration, progressive cold chunking, and pure-GPU keyframe openings with zero forced `offsetWidth` reflows.
  - Replaced high-cardinality `:has()` selectors with direct static/JS classes, removed layout-reflowing `::details-content` transitions, and eliminated remaining mobile `backdrop-filter` overrides.
  - Root-fixed desktop/iPad landscape `.md-table-vp.is-scrollable` 60Hz `±19px` oscillation by keeping `.is-scrollable` geometry-invariant, deduplicating rich `ResizeObserver` callbacks by width, deferring rich/HTML-card resizes during drawer glide, and locking scroll anchors cleanly.
- **Active-Model Bottleneck Subscription Quota (`internal/calico/{quota.go,quota_test.go}`, `web/{app.js,quota.js,quota.css,i18n.js}`, `docs/demo/`)**:
  - Scoped the footer quota ring and tooltip to the currently active agent & model (dispatch override, open live pane/worker drawer, external/history view, or router default), matching model-scoped pools across exact/base/series/family aliases and taking `min(remaining)` across matching windows (e.g., 5h vs 7d).
  - Preserved Codex `rateLimitsByLimitId` model-specific buckets in `quota.go` and highlighted the active bottleneck bucket in the quota popover (zh/en synced).
- **Unified Peer Card & Invite Copy (`web/{app.js,i18n.js}`, `docs/join/index.html`, `internal/calico/{cli.go,peer.go,i18n_test.go,join_page_test.go,v0311_peer_modal_test.go,v033_join_card_test.go}`, `docs/demo/`)**:
  - Standardized zh/en copy across Peer UI, `/join/` page, backend errors, and CLI (`Calico 名片` / `Calico Card`, `我的 Calico`, `邀请码` / `Invite code`, deduplicated share text, and tightened QR labels).

### Client / API Changes

- **`GET /api/quota`, `POST /api/quota/refresh`, and SSE `quota` event (backward compatible)**:
  - `QuotaPool` adds optional additive field `models` (`[]string`, `omitempty`) listing model IDs/aliases covered by the pool.
  - Codex `rateLimitsByLimitId` model-specific quota buckets are now preserved as additional `QuotaPool` entries alongside the primary bucket.
- **Breaking changes**: None.

---

## v0.3.14 (2026-11-28)

### Highlights

- **Frameless Canvas-Blended Rich Rendering & Zero-Scroll Mobile Ergonomics (`web/{app.css,app.js}`, `internal/calico/{rich_visuals_test.go,chat_render_perf_test.go}`, `docs/demo/`)**:
  - **Frameless Native Blending (Scheme A)**: Stripped hard outer borders from `.md-table-card`, `.md-code`, and `.rv-card` (Mermaid & inline SVG) so Markdown tables align flush with prose beneath a crisp header rule and subtle row hairlines (with seamless sticky-column canvas blending on `≥4`-column wide tables), code and diff blocks sit on a borderless soft surface (`#f5f5f7` light / `#18181b` dark) with restrained diff row tints and non-overlapping corner tags, and Mermaid/SVG diagrams blend directly into light and Linear dark canvases with calmer stroke contrast.
  - **Crisp Native Vector Mermaid & Mobile `LR → TD` Auto-Adaptation**: Switched Mermaid to native SVG text (`htmlLabels: false`, `useMaxWidth: false`) to eliminate Retina WebKit `<foreignObject>` raster blur, added readable scale floors (`≥0.85×` Mermaid, `≥10.5px` text-bearing inline SVG) and `getBBox()`-aware painted-bounds fit, and automatically adapted wide `flowchart LR` / `graph LR` diagrams (`>1.25×` container width) to vertical `TD` on mobile (`≤760px`) with separate per-viewport cache keys while keeping source code and desktop `LR` layouts untouched.
  - **Zero-Scroll Mobile Tables, Code/Diff Soft-Wrap & Full-Width Symmetry**: Emitted `data-cols` on `.md-table-card` so `1–3` column tables render full-width (`table-layout: fixed` with numeric-column ratio tuning) with zero horizontal scroll on mobile while keeping sticky-column horizontal scroll for `≥4`-column tables; added soft-wrap with hanging `+`/`−` gutter indentation for mobile code/diff blocks; reclaimed the `38px` mobile avatar rail and asymmetric `scrollbar-gutter` for symmetric `16px` margins; excluded `.rv-card` and `.md-table-card` from mist entry blur and disabled mobile `backdrop-filter` on floating rich actions.
- **Decluttered Mobile Worker Sheet Header & Collapsible Markdown Task Brief (`web/{index.html,app.css,app.js,i18n.js}`, `internal/calico/mobile_worker_sheet_ui_test.go`, `docs/demo/`)**:
  - Streamlined the mobile (`≤760px`) `#worker-drawer` header into a compact two-row band (borderless `<` return button, full-width title, fluid single-line `status · kind · model` subtitle, and at most two right actions: `⋯` overflow popover + `×` close), hiding the duplicate `#wd-summary` strip on mobile while keeping desktop (`>760px`) unchanged.
  - Added a native Top-Layer `popover="auto"` overflow menu (`#wd-more-menu`) with CSS Anchor Positioning + fixed viewport fallback and compositor-only open/close transition (zero `backdrop-filter`), housing full metadata, tap-to-copy working directory, linked thread, terminal screen toggle, full-screen popout, and 3s double-tap Ctrl-C interrupt.
  - Cleaned Calico worker dispatch envelopes and `[spilled; run ...]` machine tails in worker threads, restored full task briefs where available, rendered Markdown inside `.msg.user.is-md`, and softly collapsed long task prompts (~4 lines with gradient fade + toggle) so live execution progress stays immediately visible, backed by symmetric zh/en i18n keys.
- **Light Native Rich-Reply Guidance in Default `ROUTER.md` (`internal/calico/{cli.go,rich_visuals_test.go}`)**:
  - Added a concise bullet under `Talking to the human` in the default `ROUTER.md` template informing the router that chat natively renders Markdown tables, Mermaid diagrams (`mermaid`), inline SVG (`svg`), lightweight HTML blocks (`html-card`), KaTeX math, and fenced code blocks (plus `--file` attachments), while keeping routine replies plain text and delegating heavy visualizations or long HTML to workers via `--file`.
- **Tightened Pal Invite & Share Copy (`web/{i18n.js,app.js}`, `docs/join/index.html`, `internal/calico/{i18n_test.go,join_page_test.go,v033_join_card_test.go}`, `docs/demo/`)**:
  - Fixed subject wording in Chinese and English invite landing pages and share text (e.g., `邀请你成为好狗友` / `invites you to become pals`).

### Client / API Changes

- None (Web UI rendering/layout polish, zh/en copy fixes, default `ROUTER.md` template guidance, and synced static demo only; no HTTP API, SSE event, JSON schema, or agent `kind` changes).
- **Breaking changes**: None.

---

## v0.3.13 (2026-11-28)

### Highlights

- **Native `pi` & `omp` (`oh-my-pi`) Worker Support (`internal/calico/{bridge_common.go,acp_bridge.go,omp_bridge.go,pi_rpc_bridge.go,agents.go,models.go,server.go,chat.go,titles.go,super.go,superapi.go,cli.go}`, `web/{index.html,app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Extracted shared bridge runtime primitives into `bridge_common.go` (CLI flag parsing, PTY raw/bracketed-paste input framing, `.panes` metadata, JSONL transcript helpers, Herdr socket lifecycle reporting, and numbered approval menus) with zero regression for `doubao` and `cursor`.
  - Added `omp_bridge.go` driving native `omp acp` over the shared ACP v1 runtime: places all global flags before `acp`, always passes `--allow-home`, maps `AskPermissions` explicitly to `--approval-mode always-ask` vs `--approval-mode yolo`, translates `--effort` to `--thinking`, and reads `thinking`/`thought_level` `configOptions`.
  - Added lightweight `pi_rpc_bridge.go` driving native `pi --mode rpc` JSONL with zero external `pi-acp` dependency: handles `get_state` handshake, `agent_settled` turn settling (with `agent_end` fallback), same-cwd `--session` resume + `get_messages` transcript backfill, `extension_ui_request` menus (`select`/`confirm` via Calico's numbered approval UI, auto-cancelling `input`/`editor` to avoid headless hangs), and `clear_queue` + `abort` interruption.
  - Added fast read-only model/thinking discovery (`pi --list-models --offline` + `settings.json`, `omp models --json` + `config.yml`), kept `pi`/`omp` Worker-only in `router_kind` guards, and updated the Web UI launcher to a clean 4×2 desktop / 2×4 mobile grid with matching SVG glyphs and localized `off`/`auto` effort labels.
- **0ms Cold-Start Instant Paint Snapshot Cache (`web/{cache.js,app.js,index.html}`, `internal/calico/server.go`, `scripts/demo.sh`, `docs/demo/`)**:
  - Added `web/cache.js` providing origin + token-hash scoped `localStorage` SWR snapshots (200 KB cap with automatic trimming and `QuotaExceededError` fallback) so cold-start and PWA reopen paint the latest conversation and sidebar at **0ms** instead of waiting on initial network fetches, then reconcile live state in-place with zero DOM jump and clean logout/auth invalidation.
- **Full Chinese / English Bilingual UI & Converged "Calico's Pals" Naming (`web/{i18n.js,app.js,quota.js,index.html}`, `docs/join/index.html`, `internal/calico/server.go`, `scripts/demo/`, `docs/demo/`)**:
  - Added `web/i18n.js` with 1,552 key-for-key Chinese & English entries (pre-paint `<head>` locale initialization with zero flash, automatic system-language detection, live zero-reload switching in Preferences across all views, modals, drawers, quota popover, and `/join/` invite landing page).
  - Converged Peer Hub naming consistently across both languages to **「Calico 的好狗友 / 狗友」** and **「Calico's Pals / Pals」**, with backward-compatible localization for historical event text.
- **Mobile 60 FPS Drawers, Bidirectional Keyboard GPU FLIP, Seamless Top Immersion & Lightweight Drawer Return Stack (`web/{index.html,app.css,app.js,quota.css,quota.js}`, `docs/demo/`)**:
  - **60 FPS Mobile Drawer Drag & Dismiss**: Eliminated 7 mobile drawer frame-drop culprits (removed expensive `backdrop-filter` blur on scrims/dialogs, replaced `:has(.notepane.is-dragging)` full-tree invalidation with direct `.notes-scrim.is-dragging`, switched grabber pills to GPU `scaleX`, removed heavy shadows, cached heights on `pointerdown`, coalesced drags inside `rAF` with pure `translate3d`, and guarded `will-change` promotion/cleanup) — keeping all 4 mobile drawers at 60 FPS with 0 forced reflows.
  - **Bidirectional Keyboard GPU FLIP & Search Motion**: Added pure-GPU 240ms `translate3d` FLIP transitions for iOS/mobile keyboard expand and dismiss alongside smooth search-bar fade/slide motion (0 forced reflows).
  - **Seamless Top Immersion & Minimalist「小本本」/「Notes」**: Eliminated iOS status-bar / safe-area color seams by unifying `html`, `.app`, `.main`, `.calico-top`, and mobile `.side`/`.login` under `--bg` with pre-paint `theme-color` meta syncing, and refined the header「小本本」(`Notes`) trigger to crisp pure text with no icon on both desktop and mobile.
  - **Lightweight Mobile Drawer Return Stack**: Added an acyclic single-DOM drawer return stack (`≤1000px`, max depth 2) with native back-history integration and pure-GPU drill/return swaps — drilling from Notes into a file/thread/worker shows `< 小本本` (`< Notes`), and drilling from a thread into a file/worker shows `< 话题` (`< Thread`), restoring the parent tab and scroll position on return.

### Client / API Changes

- **New Worker Agent Kinds (backward compatible)**:
  - `pi` (display name `Pi`, binary `pi`)
  - `omp` (display name `Oh My Pi`, input alias `oh-my-pi`, binary `omp`)
- **Capability & State Endpoints (backward compatible)**:
  - `X-Calico-Agents`, `GET /api/state`, `GET /api/events` (`state` SSE), and `GET /api/devices` now include `"pi"` and `"omp"` in `machines[].agents`.
- **Agent Creation, Dispatch & Settings (backward compatible)**:
  - `POST /api/agents`, `POST /api/super/spawn`, `POST /api/super/say`, `POST /api/super/settings` (`worker_kind`), and `GET /api/transcript?kind=...&session=<id>` accept `"pi"`, `"omp"`, and alias `"oh-my-pi"`.
  - **Worker-only guard**: `POST /api/super/settings` rejects `"pi"`, `"omp"`, and `"oh-my-pi"` for `router_kind` (preserving the existing `router_kind` and returning HTTP `200`, matching `doubao` and `cursor`).
- **Model Discovery (`GET /api/models?kind=pi|omp`) (backward compatible)**:
  - Model `id` uses `<provider>/<model>` format.
  - `efforts` may include `"off"`, `"minimal"` (`pi`), or `"auto"` (`omp`) in addition to standard levels; non-reasoning models explicitly return `"efforts": []`.
- **Structured Chat & Herdr Reporting (backward compatible)**:
  - Transcripts are stored at `~/.calico/transcripts/{pi,omp}/<session_id>.jsonl` using the existing `patch` protocol (`user`/`assistant`/`tool`/`ask`).
  - Bridges report `source: "calico:pi"` / `"calico:omp"`, `agent: "pi"` / `"omp"`, and `resume_argv: ["calico", "_bridge", "pi"|"omp", ...]`.
- **Embedded Web Assets (`web/*`) (backward compatible)**:
  - Added `/i18n.js` and `/cache.js` to embedded `web.FS` and `Server.webBuild()` build-hash calculation.
- **Breaking changes**: None.

---

## v0.3.12 (2026-11-28)

### Highlights

- **Chat Rendering Performance, Frameless Rich Visuals & Markdown 2.0 (`internal/calico/server.go`, `web/{index.html,app.css,app.js,vendor/mermaid/*}`, `scripts/demo.sh`, `docs/demo/`)**:
  - **~80% Cold-Start Transfer Reduction & On-Demand Lazy Loading**: Added content-hashed gzip precompression with distinct raw/gzip ETags (`-gz`), `Vary: Accept-Encoding`, `304`, `HEAD`, and `206` Range fallback to embedded static serving, and moved xterm.js, KaTeX, and Mermaid to strict on-demand lazy loading — dropping cold-start first-screen transfer from ~2.1 MB to ~420 KB gzipped even with all `v0.3.12` features bundled, replacing global `MutationObserver` thumbnail scanning with viewport-aware `IntersectionObserver` and per-worker targeted `mdCache` invalidation.
  - **Frameless Native Mermaid, Safe SVG & Sandboxed Inline HTML Cards**: Upgraded `mdRender` to CommonMark §4.5 multi-backtick/tilde fences and rendered `mermaid` (offline local vendor), sanitized `svg`, and `html-card` / `html preview` / `html card` blocks natively into the chat surface with zero persistent gray top chrome (hover/focus micro-icons for source toggle, expand, and new window), plus automatic light/dark theme passthrough (`calico-theme` `postMessage` & CSS variables) and iframe height persistence.
  - **Tables 2.0, Code Blocks 2.0, Adaptive Image Galleries & Extended GFM**: Removed persistent top headers from code blocks and tables in favor of subtle corner tags and hover-revealed floating copy actions; added 18-line collapsible code folds (`hidden="until-found"`), diff `+`/`−` stats, right-aligned tabular numeric table columns with sticky first column and horizontal scroll affordance, 1–6+ adaptive image galleries, and GFM alerts (`NOTE`/`TIP`/`WARNING`/`CAUTION`), task lists, and safe `<details>` folds.
- **Scheme B Staggered Mist Reply Motion & Two-Stage Unread Reply UX (`internal/calico/{store.go,super.go,superapi.go}`, `web/{app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - **Staggered Mist Motion & 0px Unread Isolation**: Added subtle block-level staggered mist-emerge entrance animations for live replies at bottom (strictly isolated with 0 animations and 0px scroll drift when scrolled up, loading history, or anchored on unread), refined button micro-motion, odometer counter rolls on clap/unread badges, and Firefox `[data-closing]` fallback for `#super-jump`.
  - **Two-Stage `#super-jump` & In-Place Earlier Replies**: Upgraded `#super-jump` to a two-stage jump (`↓ N 未读` to jump to the first unread boundary without marking read → pure circular `↓` to jump to latest and sync read cursor); replying to an earlier message while scrolled up now settles cleanly in-place beneath the target message and its topic thread (`in_place: true`) without creating a jarring bottom bubble or losing scroll position.
  - **In-Place Desktop Supplement Pill & Mobile Plan B**: Clicking「补充一句」on desktop morphs the dashed pill in-place inside `.reply-opts` into a compact auto-growing input (0 vertical jump), while mobile routes cleanly to the bottom composer with target context and draft persistence.
- **Subscription Quota Badge, Official Zero-Token Routines & Lossless Worker Hibernation GC (`internal/calico/{quota.go,briefing.go,worker_gc.go,dream.go,fleet.go,history.go,server.go,store.go,super.go,superapi.go}`, `web/{index.html,app.css,app.js,quota.css,quota.js}`, `scripts/demo/`)**:
  - **Account-Level Subscription Quota Indicator (`GET /api/quota`, `POST /api/quota/refresh`, SSE `event: quota`)**: Merged a quiet 18px monochrome gauge icon directly into the desktop sidebar/rail footer (0 height increase) and mobile `⋯` menu (with a 5px corner dot only when low), backed by zero-idle-polling on-demand local status readers and a clean popover showing remaining percentage windows and reset countdowns.
  - **Optional Official Routines with Zero-Token Gating**: Added opt-in settings for Morning Briefing (`morning_brief`), Weekly Review (`weekly_review`), and Stale Task Follow-Up (`stale_follow`) in Automation → Settings, gated by deterministic Go-side checks so idle days/weeks consume zero LLM tokens.
  - **Remote System Pane Isolation, Lossless Managed Worker Hibernation GC & Dream Hygiene**: Isolated remote machines' own `calico` / `calico-dream` system panes from leaking into the Hub fleet; added configurable idle hibernation GC (`worker_idle_gc_minutes`, `worker_max_live_per_machine`) that archives managed worker sessions cleanly before reclaiming panes, wakes them losslessly via `session` resume on re-spawn/send, and expands ended worker history retention to 200; expanded nightly `dream` prompt with safe workspace and temporary-resource hygiene principles.
- **Mobile 60 FPS Send Polish, Header Slimming, Notebook Sheet, Join UX, Stable Sidebar Sort, Minimalist Links & Feishu Push Mentions (`internal/calico/{feishu_ws.go,external.go,server.go,super.go}`, `web/{index.html,app.css,app.js}`, `docs/join/index.html`, `docs/demo/`)**:
  - **Mobile Send Focus & 60 FPS Keyboard Dismissal**: Kept focus inside the composer textarea when tapping `↑` on mobile (no involuntary keyboard collapse) and eliminated forced synchronous layout thrashing during iOS/mobile keyboard resize frames.
  - **Mobile Header, Notebook Drawer & Invite Landing UX**: Slimmed the mobile top bar by moving the version-update pill into `⋯` with a 5px dot, fixed half-character text clipping and multi-line quick-reply option truncation, aligned the mobile「小本本」sheet with unified bottom drawers (`92vh`, `20px` top radius, no redundant `<`), and upgraded `docs/join/` plus the Peer Hub modal with one-tap paste and plain-HTTP camera QR scanning.
  - **Stable Sidebar Ordering, Monochrome Inline Links & Feishu Push `<at>`**: Sorted the sidebar「工作中」agent list stably by `created_at` descending (no status-poll row jumping); polished prose inline links to restrained monochrome/graphite with crisp contrast inside dark user bubbles; and automatically prefixed Feishu `<at id=ou_...>` mentions on actionable decision, approval, and error cards (omitting mentions on quiet updates and resolved cards) to trigger reliable mobile push alerts.

### Client / API Changes

- **New HTTP endpoints & SSE event (standard `s.auth`, backward compatible)**:
  - `GET /api/quota`: returns cached or on-demand refreshed `QuotaSnapshot` (`{ updated_at?, stale?, refreshing?, refresh_cooldown_sec?, agents: [{ kind, name, plan?, status, source?, updated_at?, note?, link_text?, link_url?, pools?: [{ group?, compact_full?, windows: [{ id, label, remaining_pct, resets_at? }] }] }] }`).
  - `POST /api/quota/refresh`: triggers a manual quota refresh subject to a 30s server cooldown and returns `QuotaSnapshot`.
  - SSE `/api/events` new event `quota`: pushes updated `QuotaSnapshot` JSON whenever refreshed.
- **`POST /api/super/say` & `Entry` / `DecisionPick` JSON (backward compatible)**:
  - Request body accepts optional `in_place` (`bool`): when `true` with `re` targeting an earlier entry (and not `pick`), settles the user reply beneath the target message and its topic thread without appending a bottom main-stream bubble; response echoes `"in_place": true` when applied.
  - `Entry` and `DecisionPick` add optional `in_place` (`bool`, `omitempty`).
- **`GET /api/state` (`AgentView`) (backward compatible)**:
  - `AgentView` adds optional `created_at` (`RFC3339` timestamp, `omitempty`); `agents` are sorted stably by `created_at` descending.
- **`GET /api/super/state` (`Worker`) & `GET/POST /api/super/settings` (backward compatible)**:
  - `Worker` adds optional `idle_since` (`RFC3339`, `omitempty`), `hibernating` (`bool`, `omitempty`), `startup_failed` (`bool`, `omitempty`), and `keep` (`bool`, `omitempty`).
  - `Settings` adds optional routine configs `morning_brief`, `weekly_review`, `stale_follow` (`{ enabled, at?, day? }`) and worker hibernation GC tuning fields `worker_idle_gc_minutes` (`int`) and `worker_max_live_per_machine` (`int`, `-1` disables).
- **Static Asset HTTP Negotiation (`web/*`) (backward compatible)**:
  - Embedded static text assets (`.html`, `.js`, `.css`, `.svg`, `.webmanifest`) now negotiate `Content-Encoding: gzip` with `Vary: Accept-Encoding` and representation-specific ETags (`"...-gz"` vs `"..."`).
- **Breaking changes**: None.

---

## v0.3.11 (2026-11-28)

### Highlights

- **Unified Mobile & Tablet Worker Drawer (`web/{app.css,app.js}`, `docs/demo/`)**:
  - Removed the `<= 1000px` / `> 1000px` drawer bypass gates across the sidebar (`#live-list`, `#attention`), 54px icon rail (`#rail-live`), chat/event/approval/thread links (`openWorkerFromLink`), Memory `.mem-crew` chips, and `#/w/` deep links so mobile (`<= 760px`) consistently slides up the bottom sheet and tablet (`<= 1000px`) opens the right slide-over drawer while preserving `#wd-popout` for explicit full-screen inspection.
  - Added `openWorkerFromAnywhere` so tapping a worker from the mobile sidebar (`#/`) cleanly transitions to `#/calico` before opening `#worker-drawer`, and clicking worker chips inside Memory (`#/auto`) opens `#worker-drawer` directly over Memory for both live and ended workers.
  - Eliminated double scrim overlaps during notebook/drawer handoffs, added `overscroll-behavior: contain` scroll isolation on scrims and drawer panes, anchored `#wd-thread` / `#wd-log` and refit `wdTerm` on mobile keyboard resize (`setVH`), blurred focused inputs on drawer open/close, and aligned mobile composer controls and touch targets with safe-area insets.
- **Redesigned Peer Hub Modal & Elevated Popovers (`web/{index.html,app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Replaced nested Peer Hub sub-tabs with a clean single-level 3-tab layout (`好友 / 我的名片 / 添加好友`), surfacing a restrained amber pending indicator while hiding zero counts.
  - Decluttered the modal header and footer by moving raw direct addresses, invite codes, hub IDs, and two-step card reset confirmation into a collapsed native `<details>` disclosure (`连接与高级详情`).
  - Rendered real `/api/qr` PNGs on a warm-gray dark-mode QR plate (`#e5e5e1` with multiply blend) paired with click-to-edit inline nickname auto-save and a primary copy-invite CTA, and introduced custom top-layer popover pickers inside `#int-modal` (`#222229` elevated dark surface, mobile/pending trigger width-matching, narrow-row alignment, and full keyboard navigation).
- **Antigravity Subagent Isolation & Structured Subagent/Tool Rendering (`internal/calico/{agy.go,chat.go,desktop.go,external.go,fleet.go}`, `web/{app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Eliminated Antigravity subagent session cross-talk across two layers: SQLite metadata filtering (`nesting_depth=0`, `killed=0`, `parent_conversation_id=''`, `agent_name=''`, guarded via `PRAGMA table_info` for older schemas) and transcript line-0 `SYSTEM_MESSAGE` detection across `guessAgy`, `recentAgyCLI`, `agyDesktopRows`, and `locateExternal`.
  - Read immutable line-0 `created_at` from `transcript.jsonl` in `guessAgy` to eliminate Linux `brain/<id>` directory `mtime` drift, and guarded concurrent same-directory Calico workers/router using remembered pane names (`Herdr.Name`) and line-0 identity markers.
  - Parsed Antigravity double-encoded tool arguments into structured `SubagentCall` metadata (`invoke_subagent`, Claude `Agent`/`Task`, Codex `spawn_agent`, `swarm(add)`) plus readable summaries and expandable `detail` parameter blocks for generic tools (`generate_image`, `send_message`, `update_steps`, `schedule`, `define_subagent`, `manage_task`, `manage_subagents`, and arbitrary JSON tools), rendered as restrained monochrome collapsible cards (`details.tool.subagent`) with legacy raw-JSON fallback.
- **Sidebar/Rail Polish, Tablet HTML Drawer Stability, Ended-Worker Auto-Close & 3s Interrupt Confirm (`web/{index.html,app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Restored「自动化」directly beneath「和 Calico 对话」in expanded `.side-nav` and placed `#rail-auto` + a dedicated `#rail-calico` home icon in the top navigation section of the 54px rail; restored the expanded `.side-foot` device status bar alongside compact Peer Calicos / Preferences buttons and fixed `setConnDotState()` SSE indicator updates.
  - Eliminated `#notes-pane` horizontal and vertical drift across left-sidebar collapse/expand (`0.00px` max delta via viewport-right `--notes-right` anchoring), and added a 3-second two-click safety arming confirmation before sending `Ctrl-C` from `#wd-interrupt` and `#more-menu [data-act="interrupt"]`.
  - Stabilized desktop and wide-tablet HTML artifact drawer glides (`#v-calico.has-drawer-col-cap`, gutter-free `composerMetrics` vs gutter-aware `threadMetrics`, `minmax(0, 1fr)` on tablet/mobile `.app`, and `isDesktopDrawerViewport()` resize/rotation cleanup); auto-closed `#worker-drawer` with a subtle completion toast when a live worker finishes, hid the redundant `#wd-gone` banner on read-only ended workers, and always cleared live spinners (`#wd-live` / `wdLiveCache` / `#live`) when a pane ends.
- **Minimalist Pinned Message Bar & Activity Feed Infinite Scroll (`web/{app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Refined the main-chat pinned/pending floating strip with a unified 14px linear pushpin SVG (dropping the leading dot and redundant `已钉住 ·` prefix in pin-only mode), 10px elevated hairline framing, hover/focus-revealed desktop unpin button (with 32px coarse touch targets on mobile), and a compact multi-pin selector with selection memory and `Esc` focus return.
  - Replaced machine-translated「线程」copy across the Activity Feed and Forge settings with natural Chinese（「事件来源」/「来源」/「主会话」）, merged the source picker and「订阅路由」toggle into a single-row Linear-style toolbar, and upgraded manual 40-item pagination to native `IntersectionObserver` infinite scroll.
- **25× Faster Race-Enabled Test Suite & Database Flush Cache (`internal/calico/{db.go,super.go,chat.go,gitforge_cli.go,*_test.go}`)**:
  - Reduced full `go test -race -count=1 ./...` execution time from ~350s to ~15s via `TestMain` host side-effect isolation, lazy prepared statements with an exact-JSON `flushCache` in `Super.flush()` / `saveState`, a 512 KiB initial `earlierMessages()` window, deterministic virtual timers in JS VM tests, `zip.CreateRaw` fixture reuse, and `t.Parallel()` across isolated test suites (plus `WaitDelay = 1s` hardening in `CLIProvider.runCmdWithInput`).

### Client / API Changes

- **Chat `Message` JSON (`GET /api/panes/{id}/chat`, `GET /api/external/{id}/chat`, `GET /api/panes/{id}/chat/earlier`, `GET /api/panes/{id}/snapshot`, and SSE `chat` streams)** (backward compatible):
  - Added two optional `omitempty` fields on `kind="tool"` messages:
    - `detail` (`string`, optional): formatted full tool parameters for expanded view.
    - `subagent` (`object`, optional): `{ type, role, prompt, model, id }` structured metadata for subagent invocation tools.
- **Breaking changes**: None.

---

## v0.3.10 (2026-11-28)

### Highlights

- **Zero-Flicker Sidebar/Worker Switching, Dark-Mode Anti-White-Flash & 60 FPS GPU Glides (`web/{index.html,app.css,app.js}`, `docs/demo/`)**:
  - **Worker Switching & Spinner Stability**: Eliminated `#worker-drawer` blank opacity blink on in-drawer worker switches (removed `sd-swap` fade when switching between workers, kept the previous message list visible with a 140ms delayed skeleton fallback, made re-clicking the active worker a no-op, and upgraded `#live-list` / `#rail-live` / `#attention` / `#shells` to keyed in-place DOM patching so `.active` highlights and spinning indicators never reset). Removed main-chat scroll-pause freezing (`is-scroll-paused`) so working spinners glide continuously during scrolling while keeping background-tab power-saving (`html.is-bg`).
  - **Dark-Mode Attached Image Anti-White-Flash**: Replaced all hardcoded light `#f6f6f4` image-container fills with theme-adaptive `--img-bg` (`#1b1b1f` in dark mode / `#f4f4f2` in light mode) and added a `decodedThumbs` cache with `decode()`/`load` reveal guards so dark-mode thumbnails never flash white and cached redraws appear instantaneously.
  - **60 FPS Left/Right Drawer Glides & Zero Rail Disappearance**: Added scrollbar-gutter-aware `threadMetrics` to eliminate Frame-0 reverse jumps and Frame-N double reflows across desktop drawer open/widen/narrow/close transitions, added GPU-composited `.is-drawer-narrowing` staging for returning from 50/50 split to default width, suppressed mid-glide `ResizeObserver` thrashing via `isLayoutGliding()`, and kept the 54px `.side-rail` dual-mounted and counter-translated throughout collapse/expand so rail icons stay visible on every frame.
  - **Merged Top-Left Calico Toggle, Unified 4-Icon Footer & Restrained Polish**: Merged the desktop sidebar collapse/expand control directly into the top-left Calico icon (`#side-toggle-btn` / `#side-expand-btn`, `0.00px` coordinate delta across expanded ↔ collapsed, cross-fading to a linear sidebar icon on hover); unified the expanded `.side-foot` into the exact same 4-icon strip as the 54px rail (`Automation / Peer Calicos / Devices / Preferences`) and dropped the redundant sidebar Automation text row; choreographed soft GPU handoff between the floating notebook (`#notes-pane`) and right drawers with top-bar「小本本」pill smoothly fading out while the card is open (`0px` header icon shift); removed the redundant clap button inside `#thread-drawer` while keeping main-chat claps intact.
  - **Desktop Worker Drawer Routing, macOS Clipboard Image Paste, File-Preview & Standalone PWA Link Actions**: Routed all desktop main-chat and thread-drawer worker links (including inline backtick worker mentions) directly into the right `#worker-drawer` without jumping full-screen; hardened macOS clipboard image paste (inspecting `file._itemType`, synchronous `arrayBuffer()` read initiation, UUID/hash cache matching, TIFF sniffing with optional canvas PNG transcoding, `text/html` `data:image/` fallback in `navigator.clipboard.read()`, and actionable non-HTTPS hints); fixed `#file-view` / `#rv-copy` copy buttons in HTML sandbox and CSV table modes (binding `commandfor` to persistent `fv-body`/`rv-body` with iframe-focus and plain-HTTP `execCommand` fallbacks + toast confirmation), fixed `#fv-wide` new-tab opening across regular browsers, Chrome PWA standalone windows, and remote hubs, and explicitly routed external `http(s)://` link clicks via `window.open` (with opener severing and clipboard-copy fallback if popup-blocked) in desktop standalone/app-window PWA mode so links in chat messages always open reliably.
- **Instant Memory & Automation Secondary Pages + Zero-Flash Integrations Switching (`internal/calico/{memapi.go,superapi.go,super.go,memory_io.go,peer_api.go}`, `web/{app.js,app.css}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - **Memory Page (`记忆`)**: Added lightweight summary mode (`GET /api/super/memory?summary=1&include_done=0`) with mtime/size-keyed 1-line preview caching, on-demand single-file loading (`GET /api/super/memory/file`), paginated archived tasks (`GET /api/super/memory/done`), and server-side full-text multi-term search (`GET /api/super/memory/search`). Deferred Markdown rendering, edit `<textarea>` creation, and O(|text|) worker-crew matching until cards are actually expanded or edited, cutting initial DOM nodes by >95% at 350–1,000+ archived files.
  - **Timers (`定时`) & Inbox (`收件箱`)**: Added optional server-side ended-timer pagination (`GET /api/super/timers?ended_limit=0` / `ended_only=1`), lazy-loaded ended timers, 40-row progressive Inbox pagination, and 2-phase read-then-write `syncInboxOverflow()` batching to eliminate O(N) layout thrashing.
  - **Zero-Flash Integrations (`接入`) & Instant Tab Switching**: Added per-tab in-memory stale-while-revalidate caching (`autoCache`), atomic `.is-integrations` width-class toggling coupled strictly to DOM commit (eliminating the 800px ↔ 940px cross-tab layout jolt), idle integrations pre-warming, HTTP `ETag` / `304 Not Modified` conditional polling across all automation endpoints, lazy `/api/super/lark` checks (removing the 6-second `?fresh` subprocess loop), and flicker-free Settings model selects.

### Client / API Changes

- **`GET /api/super/memory`** (backward compatible):
  - Default response (no query params) keeps full file bodies unchanged and adds optional `"done_count": number`, `"version": string`, and HTTP `ETag` / `If-None-Match` (`304 Not Modified`).
  - New optional query params: `summary=1` (returns full `text` only for up-front files `instructions.md`, `notes/index.md`, open `tasks/*.md`, `messages.md`, legacy files, and latest `dreams[0]`; deferred notes/dreams return `"summary_only": true` + `"preview": string` with empty `"text"`) and `include_done=0` (omits `tasks/done/*.md` from `files` while preserving accurate `"done_count"`).
- **New HTTP endpoints (standard `s.auth`)**:
  - `GET /api/super/memory/file?path=<relpath>`: reads a single `.md` file under `memory/`, `dreams/`, or legacy `memory.md` / `memory-archive.md`; returns `200 { file }` (`400` on invalid/traversal path, `404` if missing).
  - `GET /api/super/memory/done?offset=0&limit=60`: returns newest-first paginated `tasks/done/*.md` metadata (`summary_only: true`, `preview`) with `{ files, total, offset, limit, has_more }`.
  - `GET /api/super/memory/search?q=<query>&limit=60`: full-text multi-term AND search across `memory/**/*.md`, legacy files, and `dreams/*.md`; returns `{ query, files, dreams, total_files, total_hits, truncated }`.
- **`GET /api/super/timers`** (backward compatible):
  - Default response (no query params) unchanged; adds optional `ended_limit`, `ended_offset`, and `ended_only=1` query params returning `active_count`, `ended_count`, `ended_has_more` (and `ended` slice when `ended_only=1`).
- **HTTP `ETag` / `304 Not Modified`**:
  - Added `ETag` + `If-None-Match` (`304 Not Modified`) support to `GET /api/super/memory`, `GET /api/super/timers`, `GET /api/super/triggers`, `GET /api/super/integrations`, `GET /api/super/peers`, and `GET /api/super/settings`.
- **Breaking changes**: None.

---

## v0.3.9 (2026-11-28)

### Highlights

- **Linear Deep Graphite Dark Theme (`web/{app.css,index.html,app.js,manifest.webmanifest}`, `docs/demo/`)**:
  - Upgraded both dark-mode entry points (`@media (prefers-color-scheme: dark)` and `:root[data-theme="dark"]`) to a warm-neutral Linear Deep Graphite palette (`--bg: #111113`, `--bg-2: #151518`, `--bg-3: #1b1b1f`, `--line: #26262b`, `--line-2: #34343b`, `--code-bg: #16161a`, `--term-bg: #131316`) with lifted WCAG AA secondary/tertiary text (`--fg-2: #a8a8a3`, `--fg-3: #858580`, 5.1:1 contrast) and eye-friendly status hues (`--attn: #dfa057`, `--ok: #58c285`).
  - Replaced glaring pure-white dark-mode user bubbles (`#f2f2f0`) with soft deep charcoal bubbles (`--human-bg: #25252a`, `--human-line: #ededeb`) accented by a subtle `1px` inner rim (`rgba(255,255,255,.07)`), and elevated the dark「小本本」floating card to `#1b1b1f` with a soft top hairline highlight while leaving light mode completely unchanged.
- **Restrained Inline `进行中 / 话题` Slash Switcher in「小本本」(`web/{index.html,app.css,app.js}`, `docs/demo/`)**:
  - Restored the minimalist sticky-note card header (`小本本  M月D日` + single `×`) by removing the top tab bar and ink slider, and tucked a lightweight frameless inline slash switcher (`进行中 / 话题`, with a subtle pending micro-dot next to `话题` and full keyboard arrow-key navigation) directly into the first section heading row alongside its `+N` expand pill.
  - Switching `进行中` ↔ `话题` replaces only the first section's list in place (with a soft 130ms compositor fade-in), keeping「今日产物」and「下一条定时」permanently anchored and untouched underneath; expanding `+N` in `话题` mode unfolds overflow active topics and the folded「历史话题」sub-section in place without rebuilding DOM.
- **Desktop 54px Minimalist Icon Rail & Flat Same-Plane Split Transitions (`web/{index.html,app.css,app.js}`, `docs/demo/`)**:
  - Collapsing the desktop (`> 1000px`) left sidebar now docks into a clean 54px vertical Icon Rail (`#side-rail`) separated by a single `1px` hairline—keeping expand toggle, Calico chat (with unread/pending dot), quick New Agent `+`, running-agent monogram/status tiles (hover tooltip + click to open the right task drawer), and bottom Automation / Peer Calicos / Devices / Preferences icons always one click away.
  - Unified the desktop default width (`--drawer-default-w: clamp(440px, 34vw, 540px)`), custom drag width, and 50/50 widened split across all three right drawers (`#file-view`, `#thread-drawer`, `#worker-drawer`) so switching between artifacts, topics, and tasks keeps a rock-steady width with zero jump.
  - Eliminated the floating drop-shadow elevation feel across desktop left-sidebar collapse/expand (`> 1000px`) and right three-in-one drawer open/widen/close (`>= 1181px`): removed transition `box-shadow` and high overlay `z-index` on desktop so all three columns stay flush on the same plane while keeping 240ms GPU-composited lockstep motion (overlay shadows remain scoped to tablet/mobile sheets); smoothed the handoff between any open right three-in-one drawer and the「小本本」floating card (removing the 1-frame hard cut when clicking top-bar「小本本」), replaced discrete desktop column/sidebar width breakpoints (`1680px` / `1100px`) with continuous linear `clamp(...)` formulas for jump-free window resizing, and hardened composer `+` file-picker triggers for desktop Chrome/PWA windows (rendered `.file-picker-input` + `showPicker()`/`click()`).
- **Left Sidebar「工作中」Click-to-Drawer, Slimmed Worker Drawer Header & Aligned Topic Icons (`web/{index.html,app.css,app.js}`, `docs/demo/`)**:
  - Clicking a Calico-dispatched worker inside the desktop left sidebar「工作中」list while on the main conversation view now opens it directly in the right three-in-one task drawer (keeping the header popout link for full-screen navigation and highlighting the active worker in both the full sidebar and the 54px rail).
  - Slimmed and decluttered the right worker drawer's upper chrome to the essentials: replaced the heavy gray summary box with a single-line muted caption (full text on hover, click or Enter/Space to expand), tucked「关联话题」and「中断」into the drawer header's restrained linear icon action strip, and added a **Developer Mode** (`calico.devMode`, default off) switch in Preferences (`#/prefs`) — keeping both the right task drawer and standalone Agent views focused on clean conversation view by default (plain non-agent shells still open directly on terminal screen), and revealing frameless underlined `对话 / 屏幕 / 日志` tabs on demand when Developer Mode is enabled.
  - Unified all left-sidebar「工作中」cards into uniform equal-height minimalist 2-line rows (Line 1: display label + `Calico 派出` tag + top-right status dot; Line 2: single concise task summary or `kind · machine · dir` metadata, keeping full details in hover tooltips and the right drawer) with every「关联话题」chat-bubble icon aligned strictly on the same bottom-right vertical axis directly underneath its top-right status dot.

### Client / API Changes

- None (Web UI layout, styling, and interaction polish release only; no HTTP endpoint, SSE event, JSON schema, or CLI changes).

---

## v0.3.8 (2026-11-27)

### Highlights

- **Unified Right Three-in-One Drawer, Plan A In-Card Notebook/Threads, Centered Command Search & Smooth GPU Main-Chat Glide (`web/{index.html,app.css,app.js}`, `docs/demo/`)**:
  - Unified Artifact Preview (`#file-view`), Topic Thread Drawer (`#thread-drawer`), and new Calico-Dispatched Live Worker Drawer (`#worker-drawer`, default read-only peek bar with on-demand「直接插话」and auto-exposed approval cards) into a single `.side-drawer` shell docked in desktop Grid Column 3 (`>= 1181px`), eliminating the `v0.3.5` file-preview left blank void (`.sd-inner { width: 100% }`) and 50/50 topic-drawer bubble overlap.
  - Replaced the dual top-bar「小本本 / 话题线」buttons with a single「小本本」button and a frameless sliding in-card two-tab switcher (`事项 / 话题`) inside `#notes-pane`, plus a Raycast/Linear-style viewport-centered command search card (`#super-search`).
  - Added desktop left-sidebar collapse/expand toggle (`#side-collapse-btn` / `#side-expand-btn` / `Cmd+\`) with lockstep 240ms `cubic-bezier(0.22, 1, 0.36, 1)` pure-GPU `translate3d` glide across left sidebar, `#notes-pane`, and three-in-one drawer transitions (zero per-frame text reflow), automatically hiding the duplicate top `#crew` capsule strip on desktop (`> 1000px`) while the left sidebar is expanded (and showing it on mobile, tablet, or when sidebar is collapsed, with chip clicks opening the right worker drawer).
  - Fixed Top-Layer toast display inside open `<dialog>` modals, fixed message hover action bar stacking/hit-gap (`#v-calico .mine .msg-acts`), added `ResizeObserver` bottom/anchor scroll lock across viewport width resizing (`#v-calico .viewer` & `#td-body`), and updated the monochrome clap SVG icon from a heart to a crisp fine-line thumbs-up (`1.75px` stroke, zero emoji).
- **Compact `v2` Peer Invite Codes, `web+calico://` PWA Launch & Redesigned `/join/` Card (`internal/calico/peer.go`, `web/{manifest.webmanifest,app.js}`, `docs/join/index.html`)**:
  - Switched `encodePeerInvite` default output to compact `calico-peer://v2/<base64url>` and `/join/#2.<base64url>` (~60% shorter QR payload using short JSON keys `h/n/a/t/k/e`, `http://`-stripped top-2 IPv4/Tailscale addresses, and 128-bit base64url card tokens) while maintaining full backward compatibility with legacy `v1` invites.
  - Registered `"protocol_handlers": [{ "protocol": "web+calico", "url": "/?peer_invite=%s" }]` and `"launch_handler": { "client_mode": ["focus-existing", "auto"] }` in `web/manifest.webmanifest` and added `web+calico://join/` prefix normalization in both Go and Web UI.
  - Redesigned the zero-server `docs/join/` landing page into a minimalist invitation card with one-click preset switching (Local Node Proxy, Local Hub, Installed App `web+calico://`, Custom URL) and full `v2` / `v1` client-side decoding.

### Client / API Changes

- **Compact `v2` Peer Invite Payload (`POST /api/super/peers/invite`, `POST /api/super/peers/pair`)**:
  - `POST /api/super/peers/invite` now returns compact `v2` codes (`invite_code: "calico-peer://v2/<base64url>"`, `join_url: "https://bibibox.github.io/calico/join/#2.<base64url>"`) encoding short keys `{ h, n, a, t, k?, e? }` (`http://` omitted in `a`, `https://` preserved; `k` omitted for `"card"`, `"once"` for one-time invites; `t` uses 16-byte 128-bit base64url for permanent cards).
  - `POST /api/super/peers/pair`, `extractPeerInvite`, and `decodePeerInvite` accept both legacy `v1` (`calico-peer://v1/...`, `/join/#<v1b64>`) and new `v2` (`calico-peer://v2/...`, `/join/#2.<v2b64>`, `web+calico://join/2.<v2b64>`, `/?peer_invite=...`).
- **PWA Manifest (`GET /manifest.webmanifest`)**:
  - Added `protocol_handlers` (`web+calico` -> `/?peer_invite=%s`) and `launch_handler` (`["focus-existing", "auto"]`).
- **Breaking changes**: None (fully backward-compatible with `v1` peer invites).

---

## v0.3.7 (2026-11-27)

### Highlights

- **Lightweight Monochrome SVG Message Claps — Medium-Style Rapid Applause with Zero Token Cost (`internal/calico/{store.go,db.go,super.go,superapi.go,dream.go}`, `web/{app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Added an original monochrome fine-line SVG clap control into Calico's reply action bar (and the topic focus drawer), harmonizing cleanly with Calico's minimalist white-paper and matte-dark palette (strictly zero system emoji; hollow outline when unclapped, restrained monochrome fill with crisp `tabular-nums` count once clapped, persistently visible at rest while keeping sibling actions calm until hover or focus).
  - Supports smooth single and rapid multi-click accumulation up to `50` with 60 FPS GPU-composited (`transform` + `opacity` only, zero forced layout reflow) micro-motion: spring-eased icon pop, 6 monochrome radial hairline lines blooming over 300ms, and a floating `+1 / +2 / +3` burst pill — respecting `prefers-reduced-motion` cleanly and keeping DOM nodes in-place without rebuilding message rows mid-burst.
  - Supports right-click (`contextmenu`), mobile long-press (`520ms` with drag cancel), and keyboard `Backspace`/`Delete` to clear and undo claps with a subtle toast confirmation.
  - Aggregates rapid clicks client-side with a 350ms debounce (plus `keepalive` flush on tab hide/unload), persists directly to SQLite via a lossless `entries.claps` column migration (kept in sync with `entries.data`), broadcasts live across devices over existing SSE `event: super`, and strictly guarantees **zero router wakeups, zero triggers, and zero token consumption**.
  - Lightly surfaces `[claps:N]` positive-feedback tags and top applauded replies inside nightly `dream/input.md` to help Calico reinforce helpful response habits during memory consolidation; refreshed the interactive static demo under `docs/demo/`.

### Client / API Changes

- **New HTTP endpoint (`POST /api/chat/clap`, standard `s.auth`)**:
  - Request JSON: `{ entry_id: string, delta?: number, claps?: number, reset?: boolean }` (`id` accepted as alias for `entry_id`; defaults to `delta: 1` when none of `reset`/`claps`/`delta` is specified; values are clamped to `0..50`).
  - Response JSON (`200 OK`): `{ ok: true, entry_id: string, claps: number, max: 50, changed: boolean }`. Returns `400` for invalid `entry_id`, negative `claps`, or non-`calico` entries; `404` if the entry does not exist.
  - Strictly zero-token: never enqueues a trigger, never wakes the router, and never emits notifications.
- **`Entry.claps` (`GET /api/super`, SSE `event: super`, `GET /api/super/earlier`)**:
  - Added optional integer field `claps?: number` (`omitempty`, omitted when `0`, range `1..50`) on `Entry` objects.
  - SQLite `entries` table adds lossless column `claps INTEGER NOT NULL DEFAULT 0` with partial index `entries_claps`.
- **Breaking changes**: None.

---

## v0.3.6 (2026-11-27)

### Highlights

- **Worker Short Display Labels (`calico spawn --label`) — Zero Extra Model Calls (`internal/calico/{store.go,db.go,cli.go,super.go,superapi.go,server.go}`, `web/{index.html,app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Added optional `--label` flag to `calico spawn` (e.g. `calico spawn --name fix-pagination --label "修分页单测" "..."` or `--label "Fix Auth"`), persisted in SQLite `workers.label` with automatic lossless migration for existing databases and seamless fallback to ASCII `name` when empty.
  - Preserved `label` automatically across `calico spawn --resume <worker>` and allowed updating it when a new `--label` is provided; kept all underlying `herdr` / tmux / log / `calico send|stop|show` identifiers strictly on ASCII `name` with zero breaking changes.
  - Exposed `label` in `GET /api/state`, `GET /api/super`, `calico list`, and `calico show`, and updated the default `ROUTER.md` template to guide Calico to attach a concise 4–6 character (or ~2 English word) `--label` in the human's language on every `calico spawn`.
  - Updated Web UI and `docs/demo/` to prioritize `label` in the top active-agent crew strip, left sidebar worker list, thread drawer worker pills, and worker detail header (displaying `label` with a subtle monospace ASCII `name` subtitle, full ASCII `name` + task summary on native `title` hover, and seamless fallback to ASCII `name` when unlabeled).

### Client / API Changes

- **`POST /api/super/spawn` & CLI `calico spawn`**:
  - Request body adds optional `label?: string` (CLI: `--label <text>`, whitespace-normalized and bounded to 64 runes; omitted or empty falls back to ASCII `name`; on `--resume`, retains the previous `label` unless a new non-empty `label` is passed).
  - Response adds optional `label?: string` (omitted when empty).
- **`GET /api/state` & SSE `event: state` (`AgentView`)**:
  - Active worker entries in `agents[]` add optional `label?: string` (omitted when empty; `name` remains strictly ASCII).
- **`GET /api/super` & SSE `event: super` (`Worker`)**:
  - Entries in `workers[]` add optional `label?: string` (omitted when empty).
- **SQLite `workers` table**:
  - Added `label TEXT NOT NULL DEFAULT ''` column via automatic lossless `ALTER TABLE` migration on DB open.
- **Breaking changes**: None.

---

## v0.3.5 (2026-11-27)

### Highlights

- **60 FPS Heavy-Load Smoothness Sprint Across Desktop, iPad & Mobile (`web/{app.css,app.js,index.html}`, `docs/demo/`)**:
  - **Compositor-only topic drawer & 50/50 widen**: Registered `--thread-w` / `--file-w` as non-inheriting CSS `@property` values and scoped `--thread-w` exclusively to `#thread-drawer` (never mutating `<html>`); replaced `.app` `grid-template-columns` / `.td-inner` `width` animations and 45-frame `beginCalicoLayoutLock` polling with a fixed-position GPU `translate3d` slide and raised the tablet overlay breakpoint from `1000px` to `1180px`, lifting heavy-load drawer open/widen from ~27 FPS (167ms stalls) to ~59–60 FPS with zero LongTasks.
  - **Zero-jank sidebar & mobile route switching**: Upgraded parked `#v-calico.is-parked` from inherited `visibility: hidden` (plus descendant dot-pause selectors) to `content-visibility: hidden` (with `@supports not` fallback and never setting `inert`), and replaced mobile `<= 760px` `.main { display: none; }` tree destruction with a 1×1 stacked grid `content-visibility` switch — eliminating 167–183ms style-recalc stalls across desktop, iPad, and mobile.
  - **In-place DOM patching for SSE pushes & drawer replies**: Extended `patchSuperThread` to update middle `.event` status dots/`wstate`, `.say` pins/`.te-count`, and `.mine` `.te-count` in place with zero `replaceChild` churn, lazily deferred `ensureLiveAnchor`, and moved `renderPendingBar()` after anchor reads to prevent layout thrashing during rapid drawer sends and SSE updates.
  - **Zero-PrePaint floating side card & unified left-bias desktop reading preference**: Fixed the wide-screen (`>= 1664px`, e.g., `1920×1080`) `--notes-shift` regression so opening either floating card (`小本本` / `话题线`) consistently centers the main chat column in the remaining left space; replaced CSS `transition: transform` on the tall `.thread` container with a lightweight 60 FPS `requestAnimationFrame` matrix glide over persistent `will-change: transform`, eliminating Blink's 116ms PrePaint block.
  - **Route-return side-card stability**: Removed the always-replaying `np-swap-in` keyframe and kept wide-desktop `#notes-pane` state frozen inside parked `#v-calico` when visiting other views, so returning to the main chat reveals open side cards in place with zero blink or jitter.
  - **Removed expensive scrim blurs & layout transitions**: Dropped `backdrop-filter: blur(...)` from `.notes-scrim`, `.file-scrim`, `.thread-scrim`, `.super-jump`, and `dialog::backdrop` transitions, and eliminated layout/paint transitions (`box-shadow`, `padding`, `margin-top`) on `.notepane`.
- **Symmetrical Collapsible「话题线」Side Card & De-Collided Labels (`web/{index.html,app.css,app.js}`, `docs/demo/`)**:
  - Aligned「话题线」with「小本本」's minimalist white-paper collapse/expand pattern: wide desktop defaults to compact single-line「活跃话题」rows with a `+N 历史` pill; clicking unfolds 2nd-line nowrap metadata and the lower「历史话题」section via isolated `0fr -> 1fr` `.np-fold` grid rows without rebuilding DOM (`Esc` collapses before closing; narrow/mobile drawers open directly expanded).
  - Renamed the left sidebar's running-agent group from「进行中」to「工作中」and the right thread card sections to「活跃话题」/「历史话题」, removing duplicate「进行中」labels on the same screen.
- **Chat Stream Readability & Crew Strip Polish (`web/{app.css,app.js}`, `docs/demo/`)**:
  - **External user quote bar**: Moved the `.re` quote strip outside the dark user bubble (directly above `.mine-media` and `.msg.user`, right-aligned, single-line ellipsis, `5px` gap) for all user message types (text, image+text, image-only) so short replies stay naturally compact while keeping click-to-jump intact.
  - **Readable horizontal crew strip**: Removed `.is-tight` / `--crew-chip-max` over-truncation and hover width-expansion animations on `#crew` agent chips (`flex: 0 0 auto`, `max-inline-size: 184px` desktop / `164px` mobile), preserving full readable names with smooth horizontal scrolling and subtle fade cue on overflow.
  - **Smarter consecutive Calico message grouping**: Tightened `.say.cont` merging so consecutive Calico replies break grouping (showing an independent Calico avatar and normal paragraph spacing) whenever the previous message carries a `↳ N 条回复` thread entry or the new message quotes a different topic root.
- **Verification**: Added comprehensive unit & static contract tests (`internal/calico/v035_smoothness_test.go`), updated synced static demo (`docs/demo/`), and verified across Desktop (`1440×900` / `1920×1080`), iPad (`1024×768`), and Mobile (`390×844`) in both light and dark themes.

### Client / API Changes

- None (Web UI performance, layout, and interaction release only; no HTTP endpoint, SSE event, JSON schema, or CLI behavior changes).

---
## v0.3.4 (2026-11-27)

### Highlights

- **Native `calico update` (Alias: `calico upgrade`) CLI Self-Update (`internal/calico/{update_cli.go,updates.go,cli.go,main.go,server.go}`)**:
  - Added native `calico update` (and friendly alias `calico upgrade`) reusing Calico's hardened self-update pipeline (`selfUpdateMu`, 3x retry with IPv4 fallback, automatic proxy-failure direct IPv4 fallback, `checksums.txt` SHA-256 verification, `<tmp> version` executability check, and atomic `os.Rename` binary replacement).
  - **Local update (`calico update` / `calico update --force`)**: Compares current version against GitHub `releases/latest`, prints a friendly message when already up to date (`--force` reinstalls or switches a `dev` source build to the latest official release), atomically replaces the running binary, and automatically detects and smoothly restarts active managed services pointing to that binary (Linux `systemd --user` `calico-hub` / `calico-node`; macOS `launchd` `com.calico.node` / `com.calico.hub` with built-in `LWCR / EX_CONFIG` `bootout + bootstrap` fallback; or prints a clean manual restart hint when unmanaged).
  - **Read-only version check (`calico update --check`)**: Prints a clear current-vs-latest comparison (and supports `--all --check` to inspect the entire connected fleet) with exit code `0` and zero downloads or file changes.
  - **One-command fleet rolling update (`calico update --all`)**: Talks to the connected Hub's `/api/version` and `/api/update`, upgrading all outdated online remote nodes first (automatically leveraging Hub `yamux` relay fallback when remote nodes cannot reach GitHub directly), skipping offline/up-to-date nodes cleanly, upgrading the Hub last, and printing a structured per-machine summary.
  - Added comprehensive race-checked unit tests (`internal/calico/update_cli_test.go`) covering mock GitHub releases, checksum & broken-binary blocking, proxy-to-direct IPv4 fallback, Linux/macOS service restarts, fleet update ordering, and machine-token auth; updated `calico --help`, bilingual READMEs, and the homepage Quick Start & Upgrade docs.

### Client / API Changes

- **Paired machine token auth scope (`GET /api/version`, `POST /api/update`)**:
  - Paired computer (`kind: "machine"`) Bearer tokens are now permitted to call `GET /api/version` and `POST /api/update` so `calico update --all` works from joined nodes as well as the Hub machine. Web-only routes (`POST /api/login`, `GET /api/devices`, etc.) remain restricted (`401 Unauthorized`).
- **Breaking changes**: None.

---

## v0.3.3 (2026-11-27)

### Highlights

- **Zero-Server HTTPS Click-to-Add Landing Page (`docs/join/index.html`)**:
  - Added bilingual (EN / 中文), light/dark adaptive static landing page at `https://bibibox.github.io/calico/join/#<payload>` that parses the friend's Calico business card 100% client-side from `location.hash` with zero outbound network requests (`no-referrer`, never leaves the browser).
  - Remembers the visitor's own Calico Hub URL in `localStorage` (with one-tap local presets `http://127.0.0.1:17788` / `http://127.0.0.1:7788` and custom LAN / Tailscale input validation), jumping directly to `<myHub>/?peer_invite=...` with a fallback invite-code copy button and a restrained new-user onboarding card below.
- **Permanent Personal Business Cards & Direct `/join/#` QR Codes (`internal/calico/{peer.go,peer_api.go,hub.go,cli.go}`, `web/app.js`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Replaced the 10-minute one-time peer invite with a permanent, reusable personal business card secret persisted in SQLite (`peer_card_secret`) — safe to drop into group chats or scan hours later, paired with a manual「重置名片」action (`reset: true`) that immediately invalidates old links and QR codes without affecting already-paired friends.
  - Encoded `https://bibibox.github.io/calico/join/#<payload>` directly inside the「我的边牧名片」QR code (and lowered QR low-EC threshold to `> 180` bytes for crisper mobile scanning), so system cameras, WeChat, and Feishu open the `/join/#` page immediately; updated the primary action to「一键复制邀请链接」while keeping the raw `calico-peer://v1/...` line and backwards-compatible scanning/pasting of share copy, `/join/#` links, `?peer_invite=`, and legacy expiring `calico-peer://v1/...` codes.
- **Approval-First Bidirectional Friend Requests & `?peer_invite=` Auto-Open (`internal/calico/{peer.go,peer_api.go,cli.go}`, `web/{index.html,app.css,app.js}`, `docs/demo/`)**:
  - Opening Calico Web UI with `?peer_invite=...` (or `#peer_invite=...`) immediately strips the parameter via `history.replaceState`, auto-opens「好友边牧 → 扫码 / 粘贴加好友」with the card prefilled and previewed, and requires just one tap on「发送好友申请」.
  - Submitting a friend request now creates `pending_incoming` on the inviter (zero inbound inbox credentials granted; all `/api/peer/inbox` calls rejected until approved) and `pending_outgoing` on the requester; the inviter receives a clickable main-chat notification bar (`#peer-req-bar`), a clickable main-chat event, and a top-pinned「待审批好友申请」section in the peer modal with inline reception-mode selection and one-tap「通过 / 拒绝 / 拒绝并拉黑」actions. Approving activates both Hubs atomically via `POST /api/peer/pair/activate` (with seamless fallback for `v0.3.0–v0.3.2` Hubs).
- **Threads Side Card Visual Alignment with「小本本」(`web/app.css`, `docs/demo/`)**:
  - Unified the「话题线」side card interior inside `#notes-pane` with「小本本」's calm white-paper checklist language: matching 13px inset, delicate `10.5px` filter tabs, borderless rows with soft hover/active fill, calm 5px status dot without glow halo, and airy 2-line title + faint metadata layout.

### Client / API Changes

- **`POST /api/super/peers/invite`**:
  - Request body adds optional `reset?: boolean` (defaults to `false`; when `true`, rotates the permanent business card secret and invalidates previously shared links/QR codes).
  - Response adds `join_url: string` (`https://bibibox.github.io/calico/join/#<payload>`) and `permanent: boolean` (`true`); `expires_at` is now optional/omitted for permanent cards (kept only if an expiring invite is returned).
- **`POST /api/super/peers/pair`**:
  - `invite_code` now accepts raw `calico-peer://v1/...`, `/join/#<payload>` URLs, `?peer_invite=...` URLs, or multi-line share text.
  - Response adds `pending: boolean` (`true` when remote Hub requires approval and local peer enters `status: "pending_outgoing"`; `false` on legacy `v0.3.0–v0.3.2` immediate pairing).
- **New owner peer-approval HTTP endpoints (standard `s.auth`)**:
  - `POST /api/super/peers/{id}/approve`: Accepts optional `{ name?, mode? }`, activates a `pending_incoming` friend request on both Hubs, and returns `{ ok: true, peer }`.
  - `POST /api/super/peers/{id}/reject`: Accepts optional `{ block?: boolean }` (or `?block=1`), permanently deletes the `pending_incoming` request without issuing credentials, optionally adds `hub_id` to `peer_blocklist`, notifies the requester, and returns `{ ok: true, blocked }`.
- **New narrow peer-to-peer HTTP endpoint (`peerAuth`, Bearer `clp_` token)**:
  - `POST /api/peer/pair/activate`: Called by the inviter upon approval to deliver `outbound_token_for_b` and transition the requester's `pending_outgoing` peer record to `active`.
  - `POST /api/peer/pair/accept`: Request adds optional `request_approval?: boolean`; response adds `status?: "pending"` and omits `outbound_token_for_b` when `request_approval: true`.
- **`PeerView.status` & `PeersSummary` (`GET /api/super`, SSE `event: super`, `GET /api/super/peers`)**:
  - `PeerView.status` adds `"pending_incoming"` and `"pending_outgoing"` (in addition to `"active"`, `"paused"`, `"revoked_by_peer"`).
  - `PeersSummary` adds optional `pending_incoming?: number` and `pending_outgoing?: number` (omitted when zero; backwards-compatible).
- **`GET /api/qr`**: Lowered EC Low threshold from `> 256` to `> 180` bytes for higher scannability on `/join/#` business card QR codes.
- **Breaking changes**: None (`v0.3.0–v0.3.2` Hubs remain bidirectionally compatible).

---

## v0.3.2 (2026-11-27)

### Highlights

- **Unified Right Minimalist Side Card for「小本本」&「话题线」+ Symmetrical Top Bar (`web/{index.html,app.css,app.js}`, `docs/demo/`)**:
  - Replaced the standalone threads dropdown popover (`#calico-threads-pop`) with the exact same minimalist white-paper right floating card used by「小本本」— sharing identical placement, typography, shadows, mobile/tablet drawers, and GPU `translate3d` synchronized main-chat yield.
  - Kept two symmetrical pure-text top-bar toggles (`话题线` and `小本本`, removing the trailing count badge from `话题线` while keeping only a subtle dot when unresolved items exist): defaults to「小本本」, switches smoothly in-place between「小本本」and「话题线」, collapses cleanly to neither on second click or `×`, and persists the user's last choice (`calico.sidePane`: `notes` / `threads` / `none`).
- **Peer Hub Modal Anti-Clipping Layout & Plain-Language Reception Modes (`web/{app.css,app.js}`, `internal/calico/peer.go`, `docs/demo/`)**:
  - Fixed bottom-bar clipping on shorter screens (such as iPad landscape `1024×768`) by constraining `dialog.int-sheet[data-modal-kind="peers"]` to `max-height: min(620px, calc(100dvh - 32px))` with a fixed header/tabs/footer flex column and scrollable `flex: 1; min-height: 0; overflow-y: auto` body—guaranteeing zero footer truncation and zero tab-switch height flicker across desktop, iPad, and mobile.
  - Replaced engineering jargon with plain-language copy in the modal subtitle (`内网 / Tailscale 直连 · 令牌仅存本机`), invitation notes, and the three reception modes (`先帮我查清，草稿给我审`, `只留个便签，不自动回复`, `查完给方案，批准再干活`).
- **Calm Left Main Stream During Desktop Side-by-Side Thread Focus (`web/{app.css,app.js}`)**:
  - When replying inside the side-by-side desktop thread drawer (`> 1000px`), froze the left main conversation's scroll position, suppressed mirrored pop-in and `Calico 在想…` thinking-row animations in the left stream, and softly receded the left stream into the background (restoring full clarity immediately on hover, focus, click, or drawer close).
- **Modern Detached Rounded User Image Cards (`web/{app.css,app.js}`, `docs/demo/`)**:
  - Separated attached images out of the dark user text bubble into right-aligned rounded media cards (subtle 1px border + soft shadow, 6px gap above the compact text bubble, compact 2/3-column grid for multiple images, and pure standalone rounded cards with zero dark background wrapper for image-only messages), preserving click-to-zoom lightbox gallery navigation.

### Client / API Changes

- None.

---

## v0.3.1 (2026-11-27)

### Highlights

- **Independent Minimalist「小本本」&「话题线」with Dual Silky Motion (`web/{index.html,app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Split「小本本」and「话题线」back into two independent, harmonized plain-text top-bar triggers (zero SVG icons, subtle pending dot/count on `话题线`, automatic mutual exclusion between `#notes-pane`, `#calico-threads-pop`, search, and menu, and removed the redundant `← 话题线` back button from the thread focus drawer header).
  - Restored the pure v0.2.94 minimalist「小本本」floating card (compact header `小本本` + date + `×`, no dual tabs and no bottom `展开详情` bar) with two isolated compositor-friendly motions:
    1. **Open / close**: Smooth GPU-composited card entrance (`240ms` open / `180ms` close, `translate3d(12px, 0, 0) scale(0.985)` + `opacity`) synchronized with pure `transform: translate3d(var(--notes-shift), 0, 0)` main-chat yield so opening/closing the notebook never abruptly resizes the chat column or rewraps message text (and applies `0px` shift on ultra-wide screens where right-side breathing room already fits).
    2. **Compact ↔ expanded**: Clicking the card header, blank space, or `+N` overflow pill smoothly unfolds extra rows in-place via isolated `contain: layout style paint` CSS Grid `0fr → 1fr` disclosure without rebuilding DOM, with fast fade-out before collapse and `Esc` stepwise collapse-then-close.
- **Seamless Top Bar, Cleaner Sidebar & Integrations Polish (`internal/calico/superapi.go`, `web/{index.html,app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Removed the `.calico-top` 1px scrolled bottom hairline so the top bar blends seamlessly into the chat stream whether static or scrolled.
  - Replaced the sidebar「自动化」subtitle with a compact global overview (`N 接入 · M 定时`, prioritizing `N 接入异常 · M 定时` on errors, or `接入与定时` when empty), backed by an optional `timers_count` field on `superView`.
  - Removed the redundant `+ 添加好友边牧` button from the「自动化 → 接入」top status row, keeping friend management cleanly inside the「好友边牧」card.
- **Zero-Flicker Peer Modal, Image Paste & Sticky-Bottom Reliability (`web/{app.css,app.js}`)**:
  - **Zero-flicker Peer Modal**: Mounted the「好友边牧 · 受控收件箱」dialog structure once, switched main tabs / sub-tabs / default handling modes via in-place visibility & class updates, cached generated invites per mode, preloaded updated QR images before swapping `src`, and stabilized QR card & modal body heights so tab/mode switches never flicker or collapse into spinners.
  - **Desktop Messaging App Image Paste Recovery**: Removed the 5-second `lastModified` cutoff that split delayed clipboard copies into separate failing entries, grouped hash-named sandbox `.jpg` references with memory bitmap candidates synchronously inside `paste`, and enforced strict layered fallback (`clipboardData` file items → `navigator.clipboard.read()` across all `image/*` types → `text/html` `data:image/`), eliminating false `剪贴板里的图片已失效` errors on macOS desktop pastes.
  - **Image Attachment Send Auto-Scroll**: Added sticky-bottom tracking with capture `load`/`error` listeners on `#super-thread` and blob-URL thumbnail pre-seeding so sending messages with image attachments scrolls cleanly below the rendered image while immediately yielding if the user scrolls upward.
- **View-Switch & Long-Distance Jump Performance Overhaul (`web/{app.css,app.js}`)**:
  - **Zero-Flash, Zero-Layout-Rebuild Sidebar Navigation**: Parked `#v-calico` in a strict-contained offscreen layer (`.is-parked` with `contain: strict`, `inert`, and paused animations) instead of `display: none` so switching away from and back to main chat preserves the entire message layout tree and exact `scrollTop` with zero flash; replaced full sidebar `innerHTML` rebuilds on click with O(1) `syncSideActive()`; added signature caching and next-frame background refreshes for「自动化」,「设备」(including in-place pairing countdown patching),「偏好设置」, and Agent terminal view entry.
  - **Distance-Aware Pin / Quote / Jump-to-Bottom Scroll**: Replaced long-distance `behavior: "smooth"` scrolling across hundreds of rich bubbles with `smartScrollCalico()`: nearby targets (`<= 1.5×` viewport and `<= 1400px`) glide smoothly directly, while distant jumps teleport instantaneously (`behavior: "auto"`) to `~180px` before the target and perform a short smooth glide on the next frame followed by target highlight.

### Client / API Changes

- **`GET /api/super` & SSE `event: super` (`superView`)**: Added optional field `timers_count?: number` (count of enabled timers; backwards-compatible, omitted when zero, older clients ignore safely).
- **Breaking changes**: None.

---

## v0.3.0 (2026-11-27)

### Highlights

- **Peer Hub Controlled Inbox & Physical Auth Isolation (`internal/calico/db.go`, `peer.go`, `peer_api.go`, `server.go`)**:
  - Introduced zero-relay peer-to-peer collaboration between private Calico Hubs on the same LAN or Tailscale network while preserving strict per-owner Hub, node, and memory sovereignty.
  - Added isolated SQLite tables (`peers`, `peer_messages`, `peer_blocklist`); minted 256-bit `clp_` inbound peer tokens stored exclusively as SHA-256 hashes in SQLite, while storing outbound peer tokens solely in `SecretStore` (`~/.calico/secrets.json`, `0600`) — never mixing peer credentials into `Auth.devices` or `hubs.json`.
  - Added a dedicated narrow `peerAuth` middleware (Bearer header only, no cookies, no query params, no CORS) strictly scoped to `/api/peer/{ping,inbox,revoke}` (0 terminal / 0 file / 0 memory / 0 direct worker-spawn access), guarded unmatched `/api/*` routes through `s.auth`, and added instant one-sided pause, revoke, and hub blocklist controls.
- **Zero-Relay Bidirectional Pairing & Built-In Local QR Code Friend Adding (`internal/calico/peer.go`, `hub.go`, `web/{index.html,app.css,app.js}`, `scripts/demo/demo.js`, `docs/demo/`)**:
  - Reused `lanAddresses()` and Calico's built-in local `go-qrcode` generator (zero third-party CDN) to issue 10-minute one-time `calico-peer://v1/...` invites and high-contrast white-surface QR business cards; handshake executes atomic bidirectional token exchange with reverse `/api/peer/ping` reachability checks and HTTP redirects disabled (`CheckRedirect`).
  - Added the「好友边牧」card and paired-peer overview inside「自动化 → 接入」, reusing `<dialog class="sheet int-sheet">` for managing paired peers (per-peer pause/resume, handling mode, live latency ping, two-step revoke/block, and unblock) and adding friends via「我的边牧名片」QR card + one-click copy or「扫码 / 粘贴加好友」(browser `BarcodeDetector` live camera scan with graceful degradation to QR image upload or invite-code paste with real-time UTF-8 preview).
- **Async Investigation & Handoff Loop + `calico peer` CLI (`internal/calico/peer.go`, `super.go`, `superapi.go`, `cli.go`, `main.go`)**:
  - Routed peer exchanges to stable threads (`peer:<peer_id>:<topic_id>`) with `source="peer:<peer_id>"` so incoming peer messages never interrupt the owner's active human `chat` turn, backed by durable `integration_dedup` idempotency, dual-layer token-bucket rate limiting (per-peer 6/min burst 3, global 20/min burst 8, queue backpressure 10), L0 `notify` (0 Router wake), L1 `advise` (default read-only investigation wrapped with explicit anti-prompt-injection guardrails), and L3 `propose` readiness.
  - Added `calico peer ls|list|invite|pair|ping|send --confirm|revoke [--block]` CLI subcommands with double-latch confirmation (`--confirm` + `confirm: true`), outbound `SecretStore` / master token / private-key / common-token leak blocking, and updated `ROUTER.md` guidance.
  - Added end-to-end dual-Hub HTTP loopback race tests (`internal/calico/peer_test.go`) and regenerated `docs/demo/` via `scripts/demo.sh`.
- **Unified Dock & Thread Drawer Navigation Polish (`web/{index.html,app.css,app.js}`, `docs/demo/`)**:
  - Replaced the top-bar `panel-right` icon with an ultra-light plain-text `小本本` button aligned with the `派活 · 默认` aesthetic, showing a subtle unread dot and count badge when collapsed with pending threads.
  - Added a lightweight `← 话题线` back button at the top-left of the thread focus drawer header (`.td-head`) that closes the thread drawer and returns directly to the `话题线` tab in the right dock (and the mobile dual-tab bottom drawer), unifying the thread-list → thread-focus → back-to-list loop.

### Client / API Changes

- **`GET /api/super` & SSE `event: super` (`superView`)**: Added optional field `peers_summary?: { total, active, online, paused, enabled }` (backwards-compatible; older clients ignore it safely).
- **New narrow peer-to-peer HTTP endpoints (`/api/peer/*`, authenticated strictly by `peerAuth` Bearer `clp_` token or one-time invite code; CORS disabled)**:
  - `POST /api/peer/pair/accept`: Redeems a 10-minute one-time invite code with reverse `/api/peer/ping` verification and exchanges independent 256-bit tokens.
  - `GET /api/peer/ping`: Returns `{ ok, hub_name, version, protocol_ver, paused }`.
  - `POST /api/peer/inbox`: Delivers a structured message (`msg_id`, `topic_id`, `kind`: `ask|handoff|reply|ack`, `in_reply_to`, `hop`, `subject`, `body`, `sent_at`; max 32 KB request / 16 KB body) into the controlled inbox with idempotent dedup and rate limiting.
  - `POST /api/peer/revoke`: Notifies the remote hub of unilateral unpairing.
- **New owner peer-management HTTP endpoints (`/api/super/peers*`, standard `s.auth`)**:
  - `GET /api/super/peers`: Returns `{ hub_id, hub_name, enabled, addrs, peers, blocklist, blocked_count, summary }`.
  - `POST /api/super/peers/settings`: Updates `{ enabled?, hub_name? }`.
  - `POST /api/super/peers/invite`: Issues a 10-minute one-time invite `{ invite_code, code, hub_id, hub_name, mode, addrs, expires_at }`.
  - `POST /api/super/peers/pair`: Initiates bidirectional handshake from `{ invite_code, name?, mode? }`.
  - `PATCH /api/super/peers/{id}`: Updates `{ name?, mode?, status? }` (`active | paused | blocked`).
  - `POST /api/super/peers/{id}/ping`: Probes remote reachability and round-trip latency (`{ ok, peer_id, addr, latency_ms, remote_name, remote_version, protocol_ver, paused, error? }`).
  - `DELETE /api/super/peers/{id}[?block=1]`: Immediately revokes local hash/secret and optionally adds `hub_id` to `peer_blocklist`.
  - `POST /api/super/peers/{id}/send`: Sends a human-confirmed message (`{ topic_id?, kind?, subject?, body, in_reply_to?, hop?, confirm: true }`) with outbound secret-leak blocking.
  - `GET /api/super/peers/{id}/messages`: Lists recent peer message records.
  - `DELETE /api/super/peers/blocklist/{hub_id}`: Removes a hub from the blocklist.
- **Existing endpoint adjustments**:
  - `GET /api/qr`: Raised `text` parameter limit from 512 to 1024 bytes (auto EC Low above 256 bytes) to accommodate `calico-peer://v1/...` business card QR codes.
  - Unmatched `/api/*` paths now pass through `s.auth` before returning `404` so unauthenticated or narrow peer tokens receive `401`.
- **Breaking changes**: None.

---

## v0.2.95 (2026-11-27)

### Highlights

- **Unified Right Floating Dock「小本本 | 话题线」(`web/index.html`, `web/app.css`, `web/app.js`)**:
  - Merged the floating notebook（「小本本」）and the thread list popover（「话题线」）into a single right floating card with a minimalist dual-tab header (`小本本 | 话题线`, anchor-positioned sliding underline, unread dot + count badge) and a single `×` button.
  - Consolidated the top-bar threads and notebook controls into a single clean `panel-right` linear toggle icon (`#open-notes-btn`) matching top-bar stroke weight (`1.75px`), with subtle active-pane shading when open and an unread dot when collapsed.
  - Simplified the card to a clean single scrollable state (removed compact/expanded mode switching), preserved the wide-desktop (`>= 1360px`) left-biased main chat column (`--notes-reserve`), and upgraded open/close motion to pure compositor-layer `transform + opacity` animations (top-right origin pop on wide desktop, slide-in sheet on `< 1360px`, and unified dual-tab bottom drawer on mobile `<= 760px`).
- **Backend SSE Payload Slimming & Residual Main-Chat Jank / Idle Power-Saving Fixes (`internal/calico/superapi.go`, `web/app.css`, `web/app.js`)**:
  - Slimmed `superState()` (`GET /api/super` and SSE `event: super`) for ended (`ended` / `gone` / `stopped`) workers by rune-safely capping historical `task` (`<= 400` runes) and `last_report` (`<= 240` runes) on the response copy while leaving active workers, underlying store records, and `GET /api/super/show/{id}` / `calico show` completely lossless (~45% smaller `/api/super` payload and ~66% smaller `workers` payload in busy workspaces).
  - Eliminated 60Hz idle style/PrePaint wakeups: converted `.dot.idle` to a calm static indicator, guarded ambient animations with `@media (prefers-reduced-motion: no-preference)`, and added power-saving pause gates when the tab is hidden (`html.is-bg`), all workspaces are idle (`html.is-idle`), or the user is actively scrolling main chat (`.is-scroll-paused`).
  - Eliminated residual desktop main-chat scroll and message-insertion jank: replaced `.thread > * + *` (which caused Blink full-subtree style recalcs across 3,000+ elements on DOM updates) with flex `gap: var(--thread-gap)`, promoted `.viewer.chatbg` with `will-change: scroll-position`, removed hover `transition: opacity` layer thrashing on `.msg-acts` and message timestamps during scrolling, gated `#crew` / `.td-workers` ScrollTimeline fade masks behind `.is-overflow`, and decoupled `#super-thread` render fingerprinting from irrelevant worker `report_at`/`topic` churn (`superThreadWorkerFingerprint()`).
- **Memory Page「已结束」Progressive Time Bucketing (`web/app.js`, `web/app.css`)**:
  - Grouped `tasks/done/*.md` items chronologically descending: near 7 days by day (`今天`, `昨天`, `MM-DD 周X`, auto-expanding only the most recent day bucket), earlier in the current month by week (`M 月第 N 周`, default collapsed), and earlier months by month (`YYYY 年 M 月`, default collapsed), with per-group counts and automatic bucket expansion on search hits.
- **Decision Card Free-Text Reply Deduplication (`web/app.js`)**:
  - Kept pure option clicks as `✓ 已选：<option> · HH:MM` without emitting a duplicate user bubble, while simplifying free-text inline replies on the original decision card to a light `✓ 已回复 · HH:MM` pill instead of repeating the user's message text that already appears in the chat bubble.
- **`.filepane` Open/Close Scroll Anchor Lock (`web/app.js`)**:
  - Anchored `#super-thread` to the top visible message before opening, widening, or closing `.filepane` (such as `.csv` / `.html` / file previews) so the main chat viewport no longer drifts across layout transitions.
- **Homepage, Bilingual README & Static Demo Sync (`docs/index.html`, `README.md`, `README.zh-CN.md`, `docs/demo/`)**:
  - Highlighted Calico's Gemini / Antigravity multi-terminal command deck positioning (alongside Claude Code, Codex, and Cursor) in both English and Chinese, and regenerated `docs/demo/` via `scripts/demo.sh`.

### Client / API Changes

- **`GET /api/super` & SSE `event: super`**: Backward-compatible payload slimming — ended (`ended: true`, `status: "gone"`, or `status: "stopped"`) worker entries now cap `task` at 400 runes (`…`) and `last_report` at 240 runes (`…`) on the view snapshot. Active workers are unchanged, and full lossless worker/trigger records remain available via `GET /api/super/show/{id}` (`calico show <id>`).
- **Breaking changes**: None.

---

## v0.2.94 (2026-11-27)

### Highlights

- **Feishu Group Chat Automatic Recent Context on Direct `@Calico` (`internal/calico/feishu_ws.go`, `web/app.js`, `README.md`, `README.zh-CN.md`)**:
  - When directly `@`-mentioned in a Feishu group chat without quoting a parent message (`parentID == ""`) — across both allowlisted groups and read-only feedback groups (`feedback_chat_ids`) — Calico now fetches up to the last 10 messages via `im.v1.message.list` (`container_id_type=chat`, `sort_type=ByCreateTimeDesc`, `page_size=10`), excludes the trigger message itself plus deleted/empty messages, sorts chronologically, resolves sender names via existing caches, extracts readable text/summaries (`text`, `post`, `interactive`, `image`, `file`, `merge_forward`), enforces per-message (`<= 300` runes) and total (`<= 2500` runes, retaining newest) caps, and attaches a `[群聊最近上下文]` block to the Router prompt (keeping the Web UI user bubble concise for allowlisted groups, and embedding the context inside read-only feedback events).
  - Gracefully degrades without blocking delivery when the optional `im:message.group_msg` scope is absent or the OpenAPI request times out/errors, and skips history fetches whenever a parent message is explicitly quoted (`parentID != ""`).
  - Documented the optional `im:message.group_msg` scope in README and the Feishu integration setup modal.
- **Floating「小本本」Visual Centering, Click-to-Toggle & Top-Right Overlay Mutual Exclusion (`web/index.html`, `web/app.css`, `web/app.js`)**:
  - Positioned the desktop (`>= 1360px`) floating notebook optically within the right empty channel (55% across the free space between the main chat column and viewport edge, clamped cleanly against both edges) for balanced breathing room on `1440px` and `1728px+` displays.
  - Removed the redundant top-right `展开 / 收起` pill button from the notebook card (leaving only the minimal `×` close button); clicking the card header, empty area, or `+N` pills toggles compact/expanded directly while preserving direct task jump and artifact preview clicks.
  - Added automatic mutual exclusion between the desktop floating notebook and all top-right popovers/overlays (threads list `#calico-threads-pop`, search bar `#super-search`, and more menu `#calico-menu`): opening any overlay yields the notebook card without shifting the conversation column, and closing restores it automatically.
- **`#super-working` 0px Alignment, Scroll-Triggered 1px Top Hairline & Tiered `#crew` Compacting (`web/app.css`, `web/app.js`)**:
  - Aligned `#super-working` ("Calico 在想…") with the exact horizontal padding of `#super-thread` in both wide notebook mode (`#v-calico.has-notes`) and mobile (`<= 760px`), eliminating horizontal avatar drift (`0px` delta).
  - Replaced the 22px bottom gradient fog veil under `.calico-top` with a crisp `1px` low-opacity hairline (`rgba(0,0,0,0.06)` light / `rgba(255,255,255,0.07)` dark) that appears only once the chat stream scrolls (`scrollTop > 4`).
  - Added content-aware tiered compaction for `#crew` worker capsules (`.is-no-kind` hides secondary agent kind labels first, then `.is-tight` dynamically computes `--crew-chip-max` so overflowing strips stay crisp without slicing pills in half).
- **Whole-Card Clickable `.snap-card`, Jitter-Free `.reply-receipt` & Stale Composer `replyTo` Guards (`web/app.css`, `web/app.js`)**:
  - Converted `.snap-card` header rows into whole-card clickable buttons with subtle hover feedback and a quiet `›` chevron cue, removing the redundant `分屏预览` button box.
  - Refactored `.reply-receipt` (`<details>`) to a stable block wrapper with an `inline-flex` pill `<summary>` and a pure compositor-layer 140ms `opacity + translateY(-3px)` fade-in on `.reply-receipt[open] > .rr-body` (removing per-frame `::details-content` `block-size` reflows and `interpolate-size`), cutting open/close layout passes by ~81%, paint cost by ~66%, eliminating trailing-frame width bounce, and preventing mobile tap `.show-time` flicker.
  - Guarded `#super-composer` `replyTo` against phantom/stale quotes: auto-clears when the quoted entry is resolved/picked/dismissed or answered by a newer user message via SSE/another device, clears orphaned quotes when navigating away, opening the thread drawer, or picking another decision option while the main input is empty (preserving `replyTo` whenever a draft is typed), and supports `Escape` in `#super-input` to clear the quote.
- **Desktop Rendering & SSE Performance Overhaul (`web/app.css`, `web/app.js`)**:
  - Replaced top-level `body:has(#v-calico.has-notes) .toasts` with a lightweight `body.calico-has-notes` class toggled in `syncNotebookVisibility()`, cutting desktop SSE style-recalculation cost by 94%–96%.
  - Moved `--notes-reserve` / `--col-left` / `--col-right` statically onto `#v-calico`, scoped `--calico-top-h` writes to `#notes-pane` with an equality guard and `ResizeObserver` `borderBoxSize`, removed 260ms `.thread`/`.composer` `padding` transitions and the unused `.notes-expanded` class, and added `contain: layout style paint` on `.notepane` (cutting notebook toggle Long Tasks by ~90%).
  - Added `WeakMap` memoization for `inEntryReplyChain` / `resolveDecisionInfo` and `extractEntryArtifacts` / `renderEntryArtifacts`, hoisted `openFilePath` outside the `renderSuper` loop, skipped `/api/super/notebook` background refreshes when `!notesOpen`, added dirty-key dedup in `renderNotebook`, and excluded `#np-{tasks,files,timers}-list` from global `MutationObserver` scans.
- **Static Demo Sync (`docs/demo/`)**:
  - Regenerated `docs/demo/` via `scripts/demo.sh`.

### Client / API Changes

- **HTTP API / SSE / CLI / JSON schemas**: None.
- **Breaking changes**: None.

---

## v0.2.93 (2026-11-27)

### Highlights

- **Floating「小本本」Positioning, Fixed Width & Zero-Shift Vertical Expansion (`web/index.html`, `web/app.css`, `web/app.js`)**:
  - Anchored the desktop (`>= 1360px`) floating white-paper notebook directly alongside the right edge of the main conversation column (`32px` breathing gap, clamped against viewport edges) instead of pinning to the far-right window wall on ultrawide screens (`1600–1920px`).
  - Unified compact and expanded widths to a fixed `248px` (`0px` horizontal width jump) and removed expanded padding overrides so toggling compact/expanded causes **0px shift** on main chat bubbles and the composer.
  - Constrained expanded height to a restrained `max-height: min(48vh, 420px)` with smooth internal scrolling and a soft bottom fade, keeping the card in the upper-middle viewport well clear of the bottom composer.
  - Upgraded the tiny expand chevron into a clear `展开 ⌄` / `收起 ⌃` pill button (`>= 26px` height) and made the entire compact card body (title bar, whitespace, `+N`) click-to-expand while preserving direct artifact preview and `×` hide actions.
  - Replaced the header split-pane icon on `#open-notes-btn` with a crisp folded-corner lined notepad SVG matching the top-bar stroke style.
- **Cleaner Human-Readable Task Subtitles in `GET /api/super/notebook` (`internal/calico/notebook.go`)**:
  - Updated `memory/tasks/*.md` parsing to skip plumbing metadata lines (`Thread:`, `Workers:`, `Timer:`, etc.) and prioritize `Status` > `Next` > `Goal` (including multi-line indented items) > `Done`, stripping Markdown emphasis, backticks, and leading status emojis for clean one-line expanded subtitles.
- **Static Demo Sync (`scripts/demo/demo.js`, `docs/demo/`)**:
  - Regenerated `docs/demo/` with the updated notebook styling and interactions.

### Client / API Changes

- **`GET /api/super/notebook`**: Schema unchanged; `tasks[].note` now skips `Thread:`/`Workers:` metadata lines and surfaces clean `Status` / `Next` / `Goal` prose.
- **Breaking changes**: None.

---

## v0.2.92 (2026-11-27)

### Highlights

- **Seamless Borderless Top Bar, Transparent `#crew` & Ghost `派活 · 默认` (`web/index.html`, `web/app.css`, `web/app.js`)**:
  - Removed hard top/bottom divider rules from the Calico chat header, `#crew` strip, and thread drawer header, blending them seamlessly into the page surface with a gentle bottom fade veil.
  - Switched `#crew` worker capsules to a restrained transparent fill with a crisp 1px hairline border and container-query (`@container calico-top`) width adaptation when side drawers narrow the main column.
  - Lightened the bottom composer's default `派活 · 默认` trigger into borderless ghost gray text at rest, displaying a subtle neutral capsule only when a single-message override is active.
- **Top-Right Floating White-Paper「小本本」(`internal/calico/notebook.go`, `web/index.html`, `web/app.css`, `web/app.js`)**:
  - Added a read-only `GET /api/super/notebook` endpoint aggregating ongoing items from `memory/tasks/*.md` (falling back to live workers), today's generated deliverables (`.html`, `.csv`, `.tsv`, `.md`, etc.), and upcoming enabled timers.
  - On wide desktops (`>= 1360px`), floats a compact white-paper card (`~232px` wide, zero footer chrome) docked at the top-right showing 3 single-line ongoing items, 2 latest today's artifacts (clickable to preview directly), and 1 nearest timer with `+N` overflow hints; one-click expand unfolds all items with status notes, timestamps, and gentle internal scroll without overlapping the conversation.
  - Optically centers the chat column on wide viewports, automatically yields at `< 1360px` or when opening a right thread/file/HTML drawer (restoring cleanly on close), and stays completely absent from mobile top chrome (accessible on demand via the header icon as a bottom drawer).
- **Decision Card Silent Receipt & Inline「补充一句」(`internal/calico/store.go`, `super.go`, `superapi.go`, `web/app.js`, `web/app.css`)**:
  - Clicking an `--opt` choice now sends `pick: true` and collapses the decision card in place into a sleek collapsible `<details class="reply-receipt">` (`✓ 已选：… · HH:MM`) without cluttering the chat stream with a redundant black user bubble; Calico's follow-up reply carries a quiet quote strip (`你选择了「…」`) linking back to the decision.
  - Clicking「补充一句」opens an inline single-line input; only submitting custom text emits a normal user message bubble while recording `✓ 已补充：… · HH:MM` on the original card.
- **Light Deliverable Snapshot Cards, Sandboxed HTML Drawer & Native `.csv` / `.tsv` Table Preview (`internal/calico/cli.go`, `super.go`, `web/app.js`, `web/app.css`)**:
  - Added repeatable `calico reply --file <path>` support and light deliverable snapshot cards in Calico messages for `.html` / `.csv` / `.tsv` outputs.
  - Opening `.html` artifacts now launches an aligned (`60px` header, 0px step) desktop right split drawer or mobile `93dvh` bottom sheet hosting an opaque-origin sandboxed `<iframe sandbox="allow-scripts allow-forms allow-popups allow-modals allow-downloads" referrerpolicy="no-referrer">` (`srcdoc`), with one-click widen and open-in-new-tab controls.
  - Added native RFC 4180 `.csv` and `.tsv` table rendering in both the file preview drawer (`#file-view`) and wide reader (`#/file`), supporting quoted delimiters, escaped `""`, embedded multi-line cells, UTF-8 BOM stripping, sticky headers and row numbers, horizontal scrolling, safe 5,000-row cap with 100-row pagination, and a top-right `表格 / 原文` toggle alongside Download and exact raw Copy.
- **Memory Tab Dream Summary Slimming (`web/app.js`, `web/app.css`)**:
  - Collapsed the top Dream status summary in `自动化 → 记忆` into a single truncated muted plain-text line (`最近做梦 · … · 展开详情`), keeping the full rendered dream journal one click away without pushing instructions below the fold.
- **Static Demo Sync (`scripts/demo/demo.js`, `docs/demo/`)**:
  - Added demo `/api/super/notebook`, RFC 4180 `.csv` preview fixture, and silent decision-card receipts, and regenerated `docs/demo/`.

### Client / API Changes

- **`GET /api/super/notebook` (new, read-only)**: Returns `{ date, tasks, artifacts, timers }` summarizing active `memory/tasks/*.md` items (or live workers), today's deliverable files, and sorted upcoming enabled timers.
- **`POST /api/super/say`**: Accepts optional `pick: boolean` (when `true` with `re` pointing to a Calico `--opt` entry, records `Entry.pick` in place without emitting a user bubble and still triggers the router with a `你选择了` quote context).
- **`POST /api/super/reply` & CLI `calico reply`**: Accepts optional `files: string[]` (repeatable `--file <path>` flag on `calico reply`) to attach deliverable file paths rendered as light snapshot cards.
- **`Entry` schema (`GET /api/super`, SSE `super`, `GET /api/super/earlier`)**: Adds optional `pick?: { state: "picked" | "custom" | "dismissed", text?: string, at?: string }` and `files?: string[]`.
- **Breaking changes**: None.

---

## v0.2.91 (2026-11-27)

### Highlights

- **Memory Tab Full-Text Search & Highlighting (`web/app.js`, `web/app.css`)**:
  - Added a minimalist search bar at the top of `自动化 → 记忆` with instant filtering, a one-click clear button, IME-safe `Enter`/`Escape` handling, and a live match summary (`N 项 · M 处`).
  - Searches across titles, paths, and full Markdown content for `你的约定`, `进行中的事`, `笔记`, `已结束`, `做梦日志`, and `最近说过的话`; auto-expands matching `<details>` sections (restoring prior open/closed state when cleared), displays per-card hit counts and highlighted context snippets, highlights matched ranges in place via the CSS Custom Highlight API (`::highlight(mem-search)`) with a `<mark>` fallback, and renders a clean empty state with a quick reset button when nothing matches.
- **Explicit vs. `(inferred)` Instructions Split & One-Click Correction**:
  - Parsed `instructions.md` in read-only preview into two calm monochrome groups — `你亲口说的` (explicit rules) and `Calico 从对话中推断的` (entries tagged `(inferred)`, supporting prefix/suffix ASCII and full-width variants and multi-line sub-bullets) — without modifying `instructions.md` format or Agent/Router behavior.
  - Added lightweight inline actions on every item (`编辑` jumps into the raw Markdown editor with the corresponding line pre-selected; `删掉` on inferred items removes only those exact lines and saves back to `instructions.md` immediately with a 12-second inline `撤销` recovery bar).
- **Top Dream Status Card Summary & Inline Expand**:
  - Surfaced a concise summary of the latest `dreams/*.md` journal (lead headline + up to 3 bullet points) inside the top Dream status card alongside last/next dream timestamps, with a one-click `查看完整日志` / `收起日志` toggle to inspect the full rendered dream journal inline.
- **Static Demo Sync (`scripts/demo/demo.js`, `docs/demo/`)**:
  - Updated demo memory fixtures with sample `(inferred)` instructions and multi-day dream logs and regenerated `docs/demo/`.

### Client / API Changes

- **HTTP API / SSE / CLI**: None.
- **Memory file format (`memory/`, `dreams/`)**: Unchanged; all enhancements are read-side UI rendering plus existing `POST /api/super/memory` writes.
- **Breaking changes**: None.

---

## v0.2.90 (2026-11-27)

### Highlights

- **Feishu `merge_forward` Image/File Auto-Download & Readable Sender Labels**:
  - Fixed `code=234003` ("File not in msg") failures when downloading images nested inside `merge_forward` messages (`internal/calico/feishu_ws.go`): sub-message image downloads now fall back across enclosing `merge_forward` container `message_id`s and then `im/v1/images/:image_key` so forwarded screenshots land cleanly under `附件：`.
  - Added safe automatic file attachment downloads (`case "file"`) for standalone messages, `merge_forward` sub-messages (with outer-container fallback), and quoted parent files, enforcing a 25 MiB per-file limit, per-forward count cap, and strict filename/path-traversal sanitization (`0600` temp-dir storage).
  - Replaced masked raw `ou_…` identifiers inside expanded `merge_forward` transcripts with readable labels: allowlisted owners render as `你`, resolved contacts use their display name, and remaining senders receive stable per-forward labels (`成员 A`, `成员 B`, …).
- **Feishu Configured-State「更换机器人」Light Entry**:
  - Added an inline「更换机器人」action in the configured Feishu modal's「应用凭据」section header (`web/app.js`, `web/app.css`), opening the unified one-click wizard (`新建应用` with Border Calico persona presets or `绑定已有应用`).
  - Swapping bots is strictly atomic (`internal/calico/feishu_onboard.go`, `internal/calico/feishu_ws.go`): credentials (`app_id`, `app_secret`, `region`) and the WebSocket session are replaced only after QR confirmation, preserving existing `allow_open_ids` and `feedback_chat_ids` (prepending the newly confirmed app-scoped owner `open_id` when switching apps), while cancelling, denying, or expiring leaves the active bot completely untouched.
- **Dispatch Default Clarity & Collapsible Bottom-Bar Override Capsule**:
  - Clarified `偏好设置 → 派活默认` copy to explicitly state it serves as the fallback when no task-specific routing preference is stored in memory.
  - Collapsed the main composer's bottom-bar dispatch chips (`web/index.html`, `web/app.css`, `web/app.js`) into a restrained `派活 · 默认` pill when no single-message override is active (with hover/ARIA description summarizing memory-first routing and current fallback), expanding on click to override machine/agent/model/effort and showing the active override summary alongside a one-click `恢复默认` button when overridden.
- **`herdr` Restart Self-Healing Without Manual Approval**:
  - Hardened `herdr` connection and supervisor recovery (`internal/calico/herdr.go`, `fleet.go`, `node.go`, `server.go`, `super.go`): concurrent callers share the per-socket boot-wait window, previously connected sockets wait briefly through daemon restarts, and idempotent read RPCs retry once across mid-flight EOF/reset while mutating RPCs never retry.
  - Guarded supervisor ticks and launch-metadata pruning with `MachineHerdrOK` so transient `herdr` outages never falsely mark healthy workers `gone` or clear metadata; upon local `herdr` recovery, Calico automatically wakes a previously alive router and auto-confirms trust dialogs for the router and bypass-enabled workers without manual intervention.
- **Unquoted New Topics Preserve Unanswered `--opt` Cards**:
  - Updated pending-item resolution (`internal/calico/super.go`, `web/app.js`): sending a plain unquoted message (from Web UI or Feishu) no longer auto-clears unanswered `--opt` decision cards; cards resolve only on explicit option selection, an explicit quote targeting the card or its reply chain, or manual dismiss.
- **Restrained Neutral Unread Divider**:
  - Restored `.unread-sep` (`以下为未读消息` text and flanking gradient rules) in `web/app.css` and `docs/demo/` back to restrained neutral gray instead of orange `--attn`.

### Client / API Changes

- **`GET /api/super` & SSE `super` (`pending`)**: Unquoted user messages (`POST /api/super/say` without `re` or unquoted Feishu messages) no longer clear unanswered `--opt` pending cards; cards now clear only on explicit option click, an explicit quote referencing the card or an entry in its reply chain, or `POST /api/super/dismiss`. Payload schema is unchanged.
- **`POST /api/super/integrations/feishu/onboard`**: Now supports initiating an atomic bot swap when Feishu is already configured; active credentials and WebSocket connections remain unchanged until QR confirmation, and existing `allow_open_ids` and `feedback_chat_ids` are preserved on swap.
- **Breaking changes**: None.

---

## v0.2.89 (2026-11-27)

### Highlights

- **Restrained Visual Accent Hierarchy**:
  - Tightened `--attn` semantics across the Web UI (`web/app.css`, `web/app.js`) so everyday navigation stays calm monochrome while reserving the accent strictly for high-signal attention anchors (unread badges & divider, pending indicator dot, `>= 75%` router context warning, and error/alert states).
  - Neutralized active thread chrome — header `话题线 N` button, inline `↳ N 条回复 >` entry pill, message focus button, sidebar topic icon button, and selected topic popover row — to crisp light/dark monochrome gray with gentle hover elevation.
  - Raised the header router context gauge (`#router-ctx`) warning threshold to `>= 75%` (or active `handover`), keeping `< 75%` quiet muted gray instead of lighting up early.
  - Neutralized the bottom `待处理 / 钉住` tray bar background, border, label, and dismiss button to clean light/dark surfaces with hairline neutral borders, keeping only the single leading `--attn` indicator dot when pending items exist (and a neutral dot when all items are pinned).
  - Unified unread anchors (`.unread-sep`, `.count-pill.unread`, `.super-jump .sj-badge`), `.toast.attn`, and destructive confirm buttons onto `--attn` / `--attn-solid` tokens with zero hardcoded amber hexes.
- **4 Selectable Restrained Accent Colors**:
  - Added a 4-option accent color picker (`amber` warm amber default, `cobalt`, `pine`, `ink` pure monochrome) in `偏好设置 → 外观` directly below the light/dark theme switcher (`web/index.html`, `web/app.css`, `web/app.js`).
  - Persists per browser in `localStorage` (`calico.accent`), applies pre-paint to prevent FOUC, syncs across tabs via `storage` events, supports `radiogroup` arrow-key navigation, fits cleanly on a single row at 390px mobile width, and tunes text/border/surface tokens for WCAG AA (`>= 4.5:1`) contrast across both light and dark themes.

### Client / API Changes

- **HTTP API / SSE / CLI**: None.
- **Web browser preference**: Stores optional `calico.accent` (`"amber"` | `"cobalt"` | `"pine"` | `"ink"`, default `"amber"`) in `localStorage` and reflects non-default presets on `<html data-accent="...">`.
- **Breaking changes**: None.

---

## v0.2.88 (2026-11-27)

### Highlights

- **Feishu One-Click Bot Default Persona & 4 Circular Border Calico Avatars**:
  - Updated one-click Feishu/Lark bot creation defaults (`internal/calico/feishu_onboard.go`, `web/app.js`, `web/app.css`) with default naming (`{user}的边牧 · Calico`, falling back to `我的边牧 · Calico` when owner name is unavailable), homepage-linked description (`帮你放牧一群 Agent 的边牧｜盯进度、收结论、只把关键决策端给你 · https://bibibox.github.io/calico/`, 74 chars — cleanly within Feishu CN's 120-char and Lark Intl's 240-char limits), and 4 high-contrast circular Border Calico neckerchief avatars (`cobalt`, `terracotta`, `pine`, `plum`) bundled locally (`web/avatars/`) and on GitHub Pages (`docs/avatars/`) for CORS-safe launcher upload.
  - Added an inline persona preview card, 4-swatch radio picker + randomize button, and collapsible name/description customization with live character counters in the Feishu onboarding wizard.
- **Team Light Collaboration (Route A) Confirmation-Gated Outbound Closure**:
  - **Feishu Read-Only Feedback Group Controlled Reply**: Feedback group events (`[群只读反馈 · …]`) now carry original `message_id` and confirmation-only reply instructions; added `POST /api/super/integrations/feishu/reply` and `calico feishu reply --chat <chat_id> --reply-to <message_id> --confirm "<text>"` strictly enforcing `confirm: true`, `feedback_chat_ids` allowlist membership, mandatory `reply_to_message_id`, and cross-chat validation, sending plain-text quote replies with zero private Hub links.
  - **GitForge (`GitHub` & pluggable CLI providers) Controlled PR/MR Comment**: Added optional `ForgeCommenter` interface (`GitHubProvider.PostComment`, declarative `CLIProvider` `comment_cmd` with optional `stdin_body`), `POST /api/super/integrations/{kind}/comment`, and `calico forge comment --thread <provider>:<owner>/<repo>#<num> --confirm "<text>"` strictly gated on explicit human confirmation (`confirm: true`), plus updated `ROUTER.md` and `advise` event guardrails.

### Client / API Changes

- **Updated endpoint `POST /api/super/integrations/feishu/onboard`**:
  - Accepts optional persona fields in `create` mode: `name` (2–32 chars CN / 2–64 chars Intl), `desc` (≤120 chars CN / ≤240 chars Intl; defaults to Calico description with homepage link), and `avatar` (`"cobalt"` | `"terracotta"` | `"pine"` | `"plum"`, default `"cobalt"`). Out-of-range values return HTTP `400`.
  - Response (`FeishuOnboardView`, also returned by `GET /api/super/integrations/feishu/onboard`) now includes optional `name`, `desc`, and `avatar` echo fields.
- **Extended `GET /api/super/integrations` (`feishu.extra`)**:
  - Added `feishu.extra.onboard_presets` (`owner_name`, `default_name`, `name_template`, `fallback_name`, `default_desc`, `homepage_url`, `default_avatar`, `limits.cn`, `limits.intl`, `avatars[]`).
  - Added `supports_comment` boolean in GitForge `extra` (`true` for GitHub; reflects presence of `comment_cmd` for CLI providers).
- **New static embedded assets**:
  - Served at `/avatars/{cobalt,terracotta,pine,plum}.png` (and published at `https://bibibox.github.io/calico/avatars/{cobalt,terracotta,pine,plum}.png`).
- **New endpoint `POST /api/super/integrations/feishu/reply`**:
  - Body: `{"chat_id": "oc_...", "reply_to_message_id": "om_...", "text": "...", "confirm": true}`.
  - Requires `confirm: true`, configured `feedback_chat_ids` membership, and non-empty `reply_to_message_id`; returns `200 {"ok": true, "kind": "feishu", "chat_id": "...", "reply_to_message_id": "...", "message_id": "..."}`.
- **New endpoint `POST /api/super/integrations/{kind}/comment`**:
  - Body: `{"thread": "<provider>:<owner>/<repo>#<num>", "repo": "...", "number": 1, "kind": "pr|mr|issue", "body": "...", "confirm": true}` (`thread` or `repo`+`number`).
  - Requires `confirm: true`; returns `200 {"ok": true, "provider": "...", "repo": "...", "number": 1, "comment_id": "...", "url": "..."}`.
- **New CLI commands**:
  - `calico feishu reply --chat <chat_id> --reply-to <message_id> --confirm <text|->`
  - `calico forge comment --thread <provider>:<owner>/<repo>#<num> [--provider/--repo/--number/--kind] --confirm <text|->`
- **Pluggable CLI provider manifest (`~/.calico/providers/*.json`)**:
  - Added optional `comment_cmd` object (`cmd`, `stdin_body`, `id_path`, `url_path`) supporting `{{repo}}`, `{{number}}`, `{{mr}}`, `{{pr}}`, `{{kind}}`, `{{body}}`, `{{user}}`.
- **Breaking changes**: None.

---

## v0.2.87 (2026-11-27)

### Highlights

- **Main-Chat Unread Anchor Reliability (3 P0 + 2 P1 + P2 fixes)**:
  - Fixed stale non-bottom `scrollByRoute` snapshots hijacking navigation back to `#/calico`: leaving `#/calico` now clears `activeCalicoRestore`, and forward clicks into `#/calico` with unread messages (or snapshots older than the latest `readCursorId`) always prioritize `unreadAnchor: true`.
  - Fixed background tabs/apps silently jumping past unread replies and auto-marking them read on return: hidden tabs no longer force-scroll to bottom on incoming SSE unreads (including inside the initial 2.5s `ResizeObserver` window), arming `pendingUnreadAnchorOnVisible` to re-run standard unread anchoring on foregrounding.
  - Added natural read-cursor progression: replies sent from the topic focus drawer advance the read cursor when main chat is near bottom (or has zero unreads), and manually scrolling substantive unread messages completely past the viewport top (`rect.bottom <= top + 24px`) debounce-advances `readCursorId` to the last scrolled-past unread.
  - Kept `#unread-sep` (`sessionUnreadMarkerId`) fresh by automatically migrating stale markers (`<= readCursorId`) forward when new unread batches arrive.
  - Prevented delayed image loads from locking `fitsAtBottom` one-way to `"bottom"`: `"unread-auto"` re-evaluates `placeUnreadAnchor` as thumbnails (`img:not([src])` / async `<img>`) load within the 2.5s anchor window, flipping cleanly back to `14px` above `#unread-sep` and cancelling deferred read commits if unreads grow past one viewport; preserved full `activeCalicoRestore.until` duration across SSE updates and widened `placeUnreadAnchor` programmatic-scroll protection to `240ms`.
  - Expanded `/api/super` entry window dynamically (from 200 up to 500 entries) when `last_read_entry_id` precedes the trailing 200-entry window.
- **Wave 1 Reliability & Input Hardening**:
  - **macOS `launchd` installer (`docs/install.sh`)**: Switched `ProcessType` from `Background` to `Interactive` to avoid macOS App Nap throttling; added `launchctl print` teardown polling (up to 5s) after `bootout` plus 4-retry `bootstrap`.
  - **Nightly Dream loop guard & restart recovery (`internal/calico/dream.go`)**: Nightly dream runs now advance `last_dream` even on failure to prevent 2-minute spin loops during the 3-hour window, and persist an `active_dream` SQLite KV marker so orphan `calico · dream` workspaces are automatically cleaned up if the Hub restarts mid-dream.
  - **Safari post-IME Enter guard (`web/app.js`)**: Added a 30ms `compositionend` timestamp guard across chat composers and custom Enter-submit inputs so Safari's confirming IME Enter keydown never submits prematurely.
  - **Hub one-click update idle guard (`internal/calico/updates.go`)**: Hub self-update now waits briefly (up to 8s) and claims an exclusive restart guard (`hubUpdating`) before restarting, preventing interruption of an active Dream, Handover, or Router turn.

### Client / API Changes

- **Dynamic unread lookback on `GET /api/super` and SSE `super` events**:
  - `entries` continues to return the trailing 200 entries by default, and now expands backward up to 500 entries (including up to 10 context entries before `last_read_entry_id`) whenever `last_read_entry_id` is older than the trailing 200 entries. Existing payload schema is unchanged.
- **Hub self-update busy guard on `POST /api/update` (local Hub without `?machine=`)**:
  - When an upgrade is available and Hub is busy with an active Dream, Handover, Router turn, or queued unpaused Router trigger for more than ~8 seconds, `POST /api/update` returns HTTP `409 Conflict` with `{ "error": "<localized reason>" }` instead of interrupting in-flight work. Clients should surface the error message and allow retrying once idle. Remote node updates (`?machine=<id>`) and up-to-date checks (`latest: true`) are unaffected.
- **Breaking changes**: None.

---

## v0.2.86 (2026-11-27)

### Highlights

- **Cursor CLI (`cursor-agent acp`) Worker Support (Phase 1, Worker-only)**:
  - Extracted the shared ACP v1 stdio bridge runtime (`internal/calico/acp_bridge.go`) from `doubao_bridge.go` (zero regression for Doubao) and added `calico _bridge cursor` (`internal/calico/cursor_bridge.go`).
  - Implemented protocol guardrails: skips `authenticate` and calls `session/new` or `session/load` directly (surfaces clear auth/credential errors on `-32000` / `-32603` without launching browser popups, sets `NO_OPEN_BROWSER=1`); places global flags (`--force`, `--approve-mcps`, `--model`) before `acp` without `--yolo` or `--effort`; extracts permission details from `toolCall.content` as well as `rawInput`; handles both hyphenated (`allow-once`/`reject-once`) and underscored (`allow_once`/`reject_once`) option IDs/kinds; detects `__ask_question_skip__` so interactive model questions still prompt the user even in bypass mode; consumes `session_info_update` for session titles; preserves `replaying`/`skipReplayLog` to prevent duplicate transcript entries on `session/load`.
  - Wired Cursor across agent detection (`cursor` → `cursor-agent`, never matching generic `agent`), `--list-models` ANSI-stripped parsing, launcher 3×2 grid, composer target selector, Worker settings, transcript streaming (`~/.calico/transcripts/cursor/<session_id>.jsonl`), session resume (`--resume`), and quota/auth error detection.
- **Homepage & Live Demo Polish**:
  - Revamped homepage (`docs/index.html`) and bilingual READMEs around Super Agent delegation with light/dark visuals.
  - Updated live demo (`scripts/demo/demo.js`, `docs/demo/`) to include Cursor models and remove the initial blocked terminal approval card on `codex-1` (`w3:p1`).

### Client / API Changes

- **New agent kind `cursor`** (input alias `cursor-agent`, display label `Cursor`, binary `cursor-agent`):
  - Appears in `machines[].agents` (`X-Calico-Agents`, `GET /api/state`, `GET /api/events` `state` SSE payload, `GET /api/devices`).
  - Accepted in `POST /api/agents` (`kind`), `POST /api/super/spawn` (`kind`), `POST /api/super/say` (`kind`), `POST /api/super/settings` (`worker_kind`), and `GET /api/transcript?kind=cursor&session=<id>`.
  - **Worker-only restriction**: `POST /api/super/settings` does not allow `router_kind: "cursor"` (or `"cursor-agent"`); it preserves the previous `router_kind` and returns HTTP `200` (same guard as `doubao`).
- **Models endpoint (`GET /api/models?kind=cursor`)**:
  - Returns parsed models from `cursor-agent --list-models` with explicit empty `efforts: []` on both the top-level payload and each `models[]` item, plus `default` when marked `(default)` / `(current)`. Clients should hide effort selectors whenever `efforts` is empty.
- **Parameterized model IDs accepted**:
  - Relaxed model name validation (`modelNameRe`) in `POST /api/agents`, `POST /api/super/spawn`, `POST /api/super/say`, and `POST /api/super/settings` to allow `=` and `,` (e.g. `claude-opus-4-8[context=1m,effort=high,fast=false]`).
- **Transcript & SSE streaming**:
  - `GET /api/panes/{id}/chat` streams standard `patch` (`user` / `assistant` / `tool`) messages from `~/.calico/transcripts/cursor/<session_id>.jsonl`; bridge reports `source: "calico:cursor"`, `agent: "cursor"`, and `resume_argv: ["calico", "_bridge", "cursor", ...]`.
- **Breaking changes**: None.

---

## v0.2.85 (2026-11-26)

### Highlights

- **Mobile Calico Upward-Scroll Smoothness**: Eliminated flicker, pagination rebounds, and image DOM rebuilds while scrolling up through long Calico conversations on mobile viewports.
- **macOS Bundled Codex Discovery (#5)**: Automatically discovers `codex` bundled inside `ChatGPT.app` on macOS nodes when no standalone CLI is installed and forwards `PATH` to `herdr`.
- **Recent Antigravity CLI Transcript Recovery (#6)**: Surfaces recent (last 7 days) exited Antigravity CLI conversations in the sidebar for read-only inspection and one-click resume in `herdr`.

### Client / API Changes

- **External sessions (`GET /api/external`)**: Now includes recent exited Antigravity CLI sessions with IDs prefixed `ag-cli-` (`live: false`).
- **External takeover (`POST /api/external/{id}/takeover`)**: Returns HTTP `409 Conflict` when a concurrent resume is already in flight for the same `ag-cli-*` session ID.
- **Breaking changes**: None.

---

## v0.2.84 (2026-11-26)

### Highlights

- **Faster Remote & External Codex Loading (#4)**: Made external session cache reads lock-free, added a 4-second snapshot fallback when remote SSE chat streams stall, and disambiguated multiple tmux Codex panes in the same directory.
- **Strict Default Worker Model Policy**: Tightened default `ROUTER.md` instructions so Calico strictly honors the user's configured default worker model unless explicitly overridden or unavailable.
- **Feishu Group Routing Guard**: Prevented non-group replies from falling back to group chats.

### Client / API Changes

- **New endpoint (`GET /api/external/{id}/snapshot`)**: Returns a point-in-time message snapshot for an external session (hub forwards requests for remote nodes), allowing clients to render immediately if the SSE stream stalls.
- **Breaking changes**: None.
