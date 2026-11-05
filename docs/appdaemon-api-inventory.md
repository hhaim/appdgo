# AppDaemon public API inventory

Reviewed 2026-11-03 against the `dev` branch. This supports [the conversion design](appdaemon-api-conversion-design.md). Rows inventory public method/property names declared at class indentation in the three files, collapsing overloads and getter/setter duplicates within a file. Inherited names overlap. This is source discovery and conversion classification, not an assertion of full compatibility or an implementation plan for every helper.

| Category | Conversion contract |
|---|---|
| M | Immediate G1 memory read, local metadata/config access, or short pure computation. Logging formats locally and enqueues a bounded sink. Snapshot sizes are bounded; no mutable cache references escape. |
| G | G1-owned registration, cancellation, scheduling or routing. Return local status/handle now; events/firings arrive later. Any remote activation is tracked separately. |
| R | Worker-backed remote/storage operation: handle/admission now, result later in G1. Transport and result schema depend on the adapter. This includes extension helpers, not just v1. |
| W | Bounded background job with copied inputs and a later G1 completion. |
| C | Continuation or waiter state machine with timer/event/result callbacks; no blocking wait or coroutine object. |
| A | AppRef or deferred lifecycle action owned by G1; no cross-worker mutable app-object access. |
| D | Semantic redesign: explicit local versus HA scope, immutable handles, controlled app messaging, or an internal dispatcher mechanism. |
| O | Optional compatibility/domain module requiring its own semantics; excluded from the first core milestone. |
| X | Python/thread/dynamic-code behavior replaced by the Go ownership/packaging model, not literally ported. |

A category describes execution/translation, not priority. For example, backup/restore and registry-template queries are R but remain later adapters. Presence M helpers require declared tracked inputs and explicit unknown/unavailable behavior. Sun helpers are O until an astronomy/calendar adapter is selected. `check_for_entity` needs a Go lookup/error contract rather than a hidden remote discovery step; `Entity.entity_state_changed` becomes an internal waiter dispatcher. Full namespace mutation and HA entity creation/deletion need separate scope decisions.

## `appdaemon/adapi.py` — 109 names

Git blob: `2b0efe766ed437a61051a2cbaba45977fbfcdc77`.

| Public name | Source line | Category |
|---|---:|---|
| `app_dir` | [138](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L138) | M |
| `callback_counter` | [148](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L148) | M |
| `config_dir` | [156](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L156) | M |
| `config_model` | [165](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L165) | M |
| `global_vars` | [179](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L179) | D |
| `name` | [199](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L199) | M |
| `plugin_config` | [208](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L208) | M |
| `log` | [246](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L246) | M |
| `error` | [313](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L313) | M |
| `listen_log` | [361](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L361) | G |
| `cancel_listen_log` | [421](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L421) | G |
| `get_main_log` | [437](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L437) | M |
| `get_error_log` | [449](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L449) | M |
| `get_user_log` | [461](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L461) | M |
| `set_log_level` | [490](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L490) | M |
| `set_error_level` | [512](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L512) | M |
| `set_app_pin` | [533](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L533) | X |
| `get_app_pin` | [551](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L551) | X |
| `set_pin_thread` | [565](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L565) | X |
| `get_pin_thread` | [584](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L584) | X |
| `set_namespace` | [601](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L601) | M |
| `get_namespace` | [637](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L637) | M |
| `namespace_exists` | [646](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L646) | M |
| `add_namespace` | [660](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L660) | O |
| `remove_namespace` | [697](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L697) | O |
| `list_namespaces` | [720](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L720) | M |
| `save_namespace` | [730](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L730) | R |
| `get_app` | [752](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L752) | A |
| `get_ad_version` | [781](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L781) | M |
| `add_entity` | [795](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L795) | O |
| `entity_exists` | [832](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L832) | M |
| `split_entity` | [865](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L865) | M |
| `remove_entity` | [893](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L893) | O |
| `split_device_list` | [922](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L922) | M |
| `get_plugin_config` | [944](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L944) | M |
| `friendly_name` | [967](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L967) | M |
| `set_production_mode` | [998](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L998) | X |
| `start_app` | [1021](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1021) | A |
| `stop_app` | [1040](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1040) | A |
| `restart_app` | [1055](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1055) | A |
| `reload_apps` | [1070](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1070) | X |
| `get_dialogflow_intent` | [1089](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1089) | O |
| `get_dialogflow_slot_value` | [1112](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1112) | O |
| `format_dialogflow_response` | [1157](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1157) | O |
| `format_alexa_response` | [1183](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1183) | O |
| `get_alexa_error` | [1209](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1209) | O |
| `get_alexa_intent` | [1225](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1225) | O |
| `get_alexa_slot_value` | [1245](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1245) | O |
| `register_endpoint` | [1277](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1277) | G |
| `deregister_endpoint` | [1325](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1325) | G |
| `register_route` | [1345](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1345) | G |
| `deregister_route` | [1390](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1390) | G |
| `listen_state` | [1411](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1411) | G |
| `cancel_listen_state` | [1621](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1621) | G |
| `info_listen_state` | [1648](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1648) | M |
| `get_state` | [1669](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1669) | M |
| `set_state` | [1746](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1746) | R |
| `register_service` | [1823](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1823) | G |
| `deregister_service` | [1874](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1874) | G |
| `list_services` | [1903](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1903) | M |
| `call_service` | [1927](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L1927) | R |
| `run_sequence` | [2033](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2033) | C |
| `cancel_sequence` | [2077](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2077) | C |
| `listen_event` | [2101](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2101) | G |
| `cancel_listen_event` | [2233](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2233) | G |
| `info_listen_event` | [2278](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2278) | M |
| `fire_event` | [2295](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2295) | D |
| `parse_utc_string` | [2331](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2331) | M |
| `get_tz_offset` | [2349](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2349) | M |
| `convert_utc` | [2353](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2353) | M |
| `sun_up` | [2371](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2371) | O |
| `sun_down` | [2385](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2385) | O |
| `parse_time` | [2399](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2399) | M |
| `parse_datetime` | [2461](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2461) | M |
| `get_now` | [2525](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2525) | M |
| `get_now_ts` | [2537](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2537) | M |
| `now_is_between` | [2548](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2548) | M |
| `sunrise` | [2592](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2592) | O |
| `sunset` | [2614](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2614) | O |
| `datetime` | [2636](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2636) | M |
| `time` | [2653](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2653) | M |
| `date` | [2667](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2667) | M |
| `get_timezone` | [2680](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2680) | M |
| `timer_running` | [2689](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2689) | M |
| `cancel_timer` | [2708](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2708) | G |
| `reset_timer` | [2730](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2730) | G |
| `info_timer` | [2750](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2750) | M |
| `run_in` | [2774](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2774) | G |
| `run_once` | [2839](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2839) | G |
| `run_at` | [2909](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L2909) | G |
| `run_daily` | [3005](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3005) | G |
| `run_hourly` | [3098](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3098) | G |
| `run_minutely` | [3159](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3159) | G |
| `run_every` | [3221](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3221) | G |
| `run_at_sunset` | [3336](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3336) | O |
| `run_at_sunrise` | [3413](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3413) | O |
| `dash_navigate` | [3492](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3492) | O |
| `run_in_executor` | [3553](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3553) | W |
| `submit_to_executor` | [3577](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3577) | W |
| `create_task` | [3652](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3652) | D |
| `sleep` | [3731](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3731) | C |
| `get_entity` | [3764](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3764) | M |
| `run_in_thread` | [3770](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3770) | X |
| `get_thread_info` | [3789](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3789) | X |
| `get_scheduler_entries` | [3802](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3802) | M |
| `get_callback_entries` | [3815](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3815) | M |
| `get_entity_callbacks` | [3828](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3828) | M |
| `depends_on_module` | [3832](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3832) | X |
| `get_app_python_dependencies` | [3854](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/adapi.py#L3854) | X |

## `appdaemon/plugins/hass/hassapi.py` — 68 names

Git blob: `d6d55cdff99e509ca83072ecb9d5bcfd2849c798`.

| Public name | Source line | Category |
|---|---:|---|
| `ping` | [62](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L62) | R |
| `call_ws` | [72](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L72) | R |
| `check_for_entity` | [127](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L127) | D |
| `get_tracker_details` | [247](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L247) | M |
| `get_trackers` | [269](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L269) | M |
| `get_tracker_state` | [291](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L291) | M |
| `anyone_home` | [337](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L337) | M |
| `everyone_home` | [366](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L366) | M |
| `noone_home` | [394](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L394) | M |
| `constrain_presence` | [425](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L425) | M |
| `constrain_person` | [440](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L440) | M |
| `constrain_input_boolean` | [455](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L455) | M |
| `constrain_input_select` | [481](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L481) | M |
| `call_service` | [507](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L507) | R |
| `get_service_info` | [618](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L618) | M |
| `turn_on` | [645](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L645) | R |
| `turn_off` | [689](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L689) | R |
| `toggle` | [727](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L727) | R |
| `get_history` | [759](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L759) | R |
| `get_logbook` | [862](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L862) | R |
| `set_value` | [930](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L930) | R |
| `set_textvalue` | [961](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L961) | R |
| `set_options` | [991](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L991) | R |
| `select_option` | [1001](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1001) | R |
| `select_next` | [1032](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1032) | R |
| `select_previous` | [1042](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1042) | R |
| `select_first` | [1052](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1052) | R |
| `select_last` | [1060](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1060) | R |
| `press_button` | [1068](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1068) | R |
| `last_pressed` | [1076](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1076) | M |
| `time_since_last_press` | [1088](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1088) | M |
| `notify` | [1100](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1100) | R |
| `persistent_notification` | [1142](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1142) | R |
| `notify_android` | [1150](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1150) | R |
| `notify_ios` | [1167](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1167) | R |
| `android_tts` | [1197](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1197) | R |
| `listen_notification_action` | [1221](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1221) | G |
| `backup_full` | [1227](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1227) | R |
| `backup_partial` | [1266](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1266) | R |
| `restore_full` | [1315](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1315) | R |
| `restore_partial` | [1342](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1342) | R |
| `media_play` | [1383](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1383) | R |
| `media_pause` | [1387](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1387) | R |
| `media_play_pause` | [1391](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1391) | R |
| `media_mute` | [1395](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1395) | R |
| `media_set_volume` | [1400](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1400) | R |
| `media_seek` | [1409](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1409) | R |
| `get_calendar_events` | [1422](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1422) | R |
| `run_script` | [1481](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1481) | R |
| `render_template` | [1534](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1534) | R |
| `device_entities` | [1588](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1588) | R |
| `device_attr` | [1596](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1596) | R |
| `is_device_attr` | [1613](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1613) | R |
| `device_id` | [1621](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1621) | R |
| `areas` | [1632](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1632) | R |
| `area_id` | [1639](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1639) | R |
| `area_name` | [1646](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1646) | R |
| `area_entities` | [1653](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1653) | R |
| `area_devices` | [1660](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1660) | R |
| `integration_entities` | [1670](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1670) | R |
| `labels` | [1685](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1685) | R |
| `label_id` | [1693](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1693) | R |
| `label_name` | [1701](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1701) | R |
| `label_areas` | [1709](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1709) | R |
| `label_devices` | [1717](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1717) | R |
| `label_entities` | [1725](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1725) | R |
| `process_conversation` | [1736](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1736) | R |
| `reload_conversation` | [1824](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/plugins/hass/hassapi.py#L1824) | R |

## `appdaemon/entity.py` — 23 names

Git blob: `dfced73b41f49557caa5635753623866f01c6be1`.

| Public name | Source line | Category |
|---|---:|---|
| `set_namespace` | [44](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L44) | D |
| `set_state` | [81](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L81) | R |
| `get_state` | [131](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L131) | M |
| `listen_state` | [191](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L191) | G |
| `add` | [316](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L316) | O |
| `exists` | [344](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L344) | M |
| `call_service` | [349](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L349) | R |
| `wait_state` | [387](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L387) | C |
| `entity_state_changed` | [444](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L444) | D |
| `copy` | [455](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L455) | M |
| `is_state` | [466](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L466) | M |
| `is_on` | [489](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L489) | M |
| `turn_on` | [493](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L493) | R |
| `turn_off` | [512](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L512) | R |
| `toggle` | [531](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L531) | R |
| `entity_id` | [558](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L558) | M |
| `state` | [574](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L574) | M |
| `attributes` | [579](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L579) | M |
| `friendly_name` | [584](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L584) | M |
| `last_changed` | [589](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L589) | M |
| `last_changed_delta` | [594](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L594) | M |
| `last_changed_delta_str` | [602](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L602) | M |
| `last_changed_seconds` | [607](https://github.com/AppDaemon/appdaemon/blob/dev/appdaemon/entity.py#L607) | M |

