#!/usr/bin/env python3
"""
OneBot WS keepalive relay (websockets >=14)
关键: NapCat 反向ws客户端需要服务端定期发合法 OneBot API 请求,
否则 ~30s 判定连接死亡并断开. pylon 不发, 故中继代发 get_status.
- 对 NapCat: WS server @ :23456; 每15s发 get_status 保活
- 对 pylon : WS client -> ws://matrix-pylon:23457
- 双向透传 OneBot JSON; 透传 Authorization / X-Self-ID
"""
import asyncio
from collections import deque
from enum import Enum
import json
import logging
import os
from pathlib import Path
import re
import time
import websockets

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
log = logging.getLogger("relay")

PYLON_URL = "ws://matrix-pylon:23457"
LISTEN_PORT = 23456
HB_INTERVAL = 15  # 秒
HB_ECHO_PREFIX = "__relay_hb_"
RECENT_SEND_TTL = 90
RECENT_SEND_MAX = 512
RECENT_PYLON_SENDS = deque()
SUPPRESSED_MESSAGE_IDS = deque()
MX_SELF_DISPLAY_NAME = os.getenv("MX_SELF_DISPLAY_NAME", "fcxxz")
MX_SELF_USER_ID = os.getenv("MX_SELF_USER_ID", "@bridge:example.org")
ASTRBOT_MX_TRIGGER_HOST = os.getenv("ASTRBOT_MX_TRIGGER_HOST", "astrbot")
ASTRBOT_MX_TRIGGER_PORT = 23501
ASTRBOT_MX_TRIGGER_TIMEOUT = 5
STATE_PATH = "/state/auto_forward_state.json"
MX_INTERNAL_RE = re.compile(r"^【MX ([^|】]+)\|([^】]+)】(.*)$", re.S)
MX_VISIBLE_RE = re.compile(r"^【MX ([^】]+)】(.*)$", re.S)
CQ_AT_RE = re.compile(r"\[CQ:at,[^\]]+\]")
HTML_TAG_RE = re.compile(r"<[^>]+>")
MX_HTML_MENTION_RE = re.compile(
    r"^\s*<a\b[^>]*\bhref=(['\"])(?:https://matrix\.to/#/)?@[^'\"]+\1[^>]*>.*?</a>",
    re.I | re.S,
)

# --- napcat -> pylon 方向的 @ 归属修正 ---
# pylon 只对 at 段生成 Matrix mention, 而 at(QQ 主体) 会被它算到该桥 login 的真实 MX 用户头上。
#   1) 群友直接 @ QQ 主体 = 叫 bot 本身, 不该惊动 MX 后面的人 -> at(self) 段换成可见文本。
#   2) QQ 的引用回复会自动附一个 @被引用者; 被引用消息是主体号发的(机器人自己发的 / 经桥代发的)时,
#      它指向主体号。Matrix 侧的引用与提醒由 pylon 按“被回复消息在 Matrix 的发送者”生成
#      (经桥代发的消息会 mention 它的 MX 作者), 用不上这个 at 段 -> 紧随 reply 段的那个直接丢弃。
SELF_QQ_FALLBACK_NAME = os.getenv("SELF_QQ_FALLBACK_NAME", "QQ")
SELF_GROUP_NAMES_PATH = Path("/state/self_group_names.json")
SELF_GROUP_NAMES: dict = {}


def _load_self_group_names():
    global SELF_GROUP_NAMES
    try:
        data = json.loads(SELF_GROUP_NAMES_PATH.read_text(encoding="utf-8"))
    except FileNotFoundError:
        data = {}
    except Exception:
        log.exception("failed to load self group names")
        data = {}
    SELF_GROUP_NAMES = data if isinstance(data, dict) else {}


def _learn_self_group_name(data, self_id):
    # 机器人自己在群里发的每条消息都带着它当时的群名片, 顺手记下给“剥 @ 换文本”显示用(名片会改, 不能写死)。
    self_str = _as_str(self_id)
    group_id = _as_str(data.get("group_id"))
    if not self_str or not group_id or data.get("message_type") != "group":
        return
    if _as_str(data.get("user_id")) != self_str:
        return
    sender = data.get("sender")
    if not isinstance(sender, dict):
        return
    name = _as_str(sender.get("card") or sender.get("nickname")).strip()
    if not name or SELF_GROUP_NAMES.get(group_id) == name:
        return
    SELF_GROUP_NAMES[group_id] = name
    try:
        SELF_GROUP_NAMES_PATH.write_text(
            json.dumps(SELF_GROUP_NAMES, ensure_ascii=False), encoding="utf-8"
        )
    except Exception:
        log.exception("failed to save self group names")


def _self_display_name(group_id):
    return _as_str(SELF_GROUP_NAMES.get(_as_str(group_id))) or SELF_QQ_FALLBACK_NAME


def _is_at_segment_for(segment, qq):
    return (
        isinstance(segment, dict)
        and segment.get("type") == "at"
        and _as_str((segment.get("data") or {}).get("qq")) == _as_str(qq)
    )


def _transform_napcat_segments_for_pylon(message, data, self_id):
    self_str = _as_str(self_id)
    if not self_str:
        return message

    self_name = _self_display_name(data.get("group_id"))
    auto_at_index = 1 if message and isinstance(message[0], dict) and message[0].get("type") == "reply" else -1
    transformed = []
    for index, segment in enumerate(message):
        if not _is_at_segment_for(segment, self_str):
            transformed.append(segment)
        elif index != auto_at_index:
            transformed.append({"type": "text", "data": {"text": f"@{self_name} "}})
    return transformed


def _transform_napcat_cq_for_pylon(message, data, self_id):
    self_str = _as_str(self_id)
    if not self_str:
        return message
    self_name = _self_display_name(data.get("group_id"))
    at_self = rf"\[CQ:at,qq={self_str}[,\]]"
    stripped = re.sub(rf"(\[CQ:reply,id=[^\],]+\]){at_self}", r"\1", message, count=1)
    return re.sub(at_self, lambda _match: f"@{self_name} ", stripped)


def _transform_napcat_event_for_pylon(msg, self_id=""):
    try:
        data = json.loads(msg)
    except (TypeError, json.JSONDecodeError):
        return msg
    if not isinstance(data, dict):
        return msg
    if data.get("post_type") not in {"message", "message_sent"}:
        return msg
    _learn_self_group_name(data, self_id)
    message = data.get("message")
    if isinstance(message, list):
        data["message"] = _transform_napcat_segments_for_pylon(message, data, self_id)
    elif isinstance(message, str):
        data["message"] = _transform_napcat_cq_for_pylon(message, data, self_id)
    else:
        return msg
    return json.dumps(data, ensure_ascii=False, separators=(",", ":"))


def transform_napcat_event_for_pylon(msg, self_id=""):
    # 这段在 napcat -> pylon 主路径上: 任何异常都原样放行, 不能让会话断掉。
    try:
        return _transform_napcat_event_for_pylon(msg, self_id)
    except Exception:
        log.exception("napcat -> pylon transform failed, forwarding untransformed")
        return msg


class PumpResult(Enum):
    CLOSED = "closed"
    ERROR = "error"


def _as_str(value):
    if value is None:
        return ""
    return str(value)


def _canonical_message(message):
    if isinstance(message, str):
        return message
    return json.dumps(message, sort_keys=True, ensure_ascii=False, separators=(",", ":"))


def _json_number(value):
    text = _as_str(value).strip()
    return int(text) if text.isdigit() else value


def _pylon_send_signature(data):
    if not isinstance(data, dict):
        return None
    action = data.get("action")
    if action not in {"send_group_msg", "send_private_msg", "send_msg"}:
        return None
    params = data.get("params") or {}
    if not isinstance(params, dict):
        return None

    message = params.get("message")
    if action == "send_group_msg" or params.get("message_type") == "group":
        group_id = params.get("group_id")
        if group_id is None or message is None:
            return None
        return ("group", _as_str(group_id), _canonical_message(message))
    if action == "send_private_msg" or params.get("message_type") == "private":
        user_id = params.get("user_id")
        if user_id is None or message is None:
            return None
        return ("private", _as_str(user_id), _canonical_message(message))
    return None


def _message_id_from_response(data):
    response_data = data.get("data")
    if isinstance(response_data, dict):
        message_id = response_data.get("message_id")
        if message_id is not None:
            return _as_str(message_id)
    return None


def _message_id_from_event(data):
    message_id = data.get("message_id")
    if message_id is None:
        return None
    return _as_str(message_id)


def _napcat_message_signature(data, self_id):
    if not isinstance(data, dict):
        return None
    post_type = data.get("post_type")
    if post_type not in {"message", "message_sent"}:
        return None
    if self_id and _as_str(data.get("user_id")) != _as_str(self_id):
        return None
    if data.get("message") is None:
        return None

    message_type = data.get("message_type")
    if message_type == "group":
        group_id = data.get("group_id")
        if group_id is None:
            return None
        return ("group", _as_str(group_id), _canonical_message(data.get("message")))
    if message_type == "private":
        user_id = data.get("target_id") or data.get("sender", {}).get("user_id")
        if user_id is None:
            user_id = data.get("user_id")
        return ("private", _as_str(user_id), _canonical_message(data.get("message")))
    return None


def _message_text(message):
    if isinstance(message, str):
        return message
    if not isinstance(message, list):
        return ""
    parts = []
    for segment in message:
        if not isinstance(segment, dict):
            continue
        if str(segment.get("type") or "").lower() == "text":
            data = segment.get("data")
            if isinstance(data, dict):
                parts.append(str(data.get("text") or ""))
            else:
                parts.append(str(segment.get("text") or ""))
        elif str(segment.get("type") or "").lower() in {"at", "mention"}:
            parts.append(" ")
    return "".join(parts)


def _mx_sender_from_text(text):
    match = MX_INTERNAL_RE.match(str(text or ""))
    if match:
        return {
            "display": match.group(1).strip() or MX_SELF_DISPLAY_NAME,
            "user_id": match.group(2).strip() or MX_SELF_USER_ID,
            "body": match.group(3),
            "internal": True,
        }
    match = MX_VISIBLE_RE.match(str(text or ""))
    if match:
        return {
            "display": match.group(1).strip() or MX_SELF_DISPLAY_NAME,
            "user_id": MX_SELF_USER_ID,
            "body": match.group(2),
            "internal": False,
        }
    return {
        "display": MX_SELF_DISPLAY_NAME,
        "user_id": MX_SELF_USER_ID,
        "body": str(text or ""),
        "internal": False,
    }


def _mx_sender_from_message(message):
    return _mx_sender_from_text(_message_text(message))


def _mx_visible_prefix(display):
    if display == MX_SELF_DISPLAY_NAME:
        return f"{display}："
    return f"【MX {display}】"


def _format_mx_sender_text(text):
    if not isinstance(text, str):
        return text
    sender = _mx_sender_from_text(text)
    return _mx_visible_prefix(sender["display"]) + sender["body"]


def _format_mx_sender_segments(message):
    if not isinstance(message, list):
        return
    for segment in message:
        if not isinstance(segment, dict):
            continue
        if str(segment.get("type") or "").lower() != "text":
            continue
        data = segment.get("data")
        if isinstance(data, dict) and isinstance(data.get("text"), str):
            data["text"] = _format_mx_sender_text(data["text"])
            return
        if isinstance(segment.get("text"), str):
            segment["text"] = _format_mx_sender_text(segment["text"])
            return
    message.insert(0, {"type": "text", "data": {"text": _mx_visible_prefix(MX_SELF_DISPLAY_NAME)}})


def format_pylon_send_for_napcat(msg):
    try:
        data = json.loads(msg)
    except (TypeError, json.JSONDecodeError):
        return msg
    if not isinstance(data, dict):
        return msg
    if _pylon_send_signature(data) is None:
        return msg

    params = data.get("params")
    if not isinstance(params, dict):
        return msg
    message = params.get("message")
    if isinstance(message, str):
        params["message"] = _format_mx_sender_text(message)
    elif isinstance(message, list):
        _format_mx_sender_segments(message)
    return json.dumps(data, ensure_ascii=False, separators=(",", ":"))


def _load_state():
    try:
        with open(STATE_PATH, "r", encoding="utf-8") as handle:
            data = json.load(handle)
    except FileNotFoundError:
        data = {}
    except Exception:
        log.exception("failed to load auto forward state")
        data = {}
    if not isinstance(data, dict):
        data = {}
    disabled = data.get("disabled")
    if not isinstance(disabled, dict):
        data["disabled"] = {}
    return data


def _save_state(data):
    directory = os.path.dirname(STATE_PATH)
    if directory:
        os.makedirs(directory, exist_ok=True)
    tmp_path = f"{STATE_PATH}.tmp"
    with open(tmp_path, "w", encoding="utf-8") as handle:
        json.dump(data, handle, ensure_ascii=False, indent=2, sort_keys=True)
        handle.write("\n")
    os.replace(tmp_path, STATE_PATH)


def is_auto_forward_disabled(group_id, user_id):
    data = _load_state()
    group = data.get("disabled", {}).get(_as_str(group_id), {})
    return isinstance(group, dict) and _as_str(user_id) in group


def apply_auto_forward_command(group_id, user_id, display, mode):
    group_id = _as_str(group_id)
    user_id = _as_str(user_id)
    display = _as_str(display).strip() or user_id
    data = _load_state()
    disabled = data.setdefault("disabled", {})
    group = disabled.setdefault(group_id, {})
    if mode == "off":
        already = user_id in group
        group[user_id] = {"display": display, "updated_at": int(time.time())}
        _save_state(data)
        if already:
            return "你在本群的 Matrix -> QQ 自动转发已经是关闭状态。"
        return "已关闭你在本群的 Matrix -> QQ 自动转发。"
    if mode == "on":
        already = user_id not in group
        group.pop(user_id, None)
        if not group:
            disabled.pop(group_id, None)
        _save_state(data)
        if already:
            return "你在本群的 Matrix -> QQ 自动转发已经是开启状态。"
        return "已开启你在本群的 Matrix -> QQ 自动转发。"
    return "用法：@转发机器人 auto on 或 @转发机器人 auto off"


def _command_text_without_mentions(text):
    text = CQ_AT_RE.sub(" ", str(text or ""))
    text = text.replace("\u3000", " ").strip()
    while True:
        html_mention = MX_HTML_MENTION_RE.match(text)
        if html_mention:
            text = text[html_mention.end():].strip()
            continue
        if not text.startswith("@"):
            break
        match = re.match(r"@\S+", text)
        if not match:
            break
        text = text[match.end():].strip()
    text = HTML_TAG_RE.sub(" ", text)
    return " ".join(text.split()).lower()


def extract_auto_forward_command(data):
    if not isinstance(data, dict):
        return None
    params = data.get("params")
    if not isinstance(params, dict):
        return None
    action = data.get("action")
    if action != "send_group_msg" and params.get("message_type") != "group":
        return None
    group_id = params.get("group_id")
    if group_id is None:
        return None
    message = params.get("message")
    sender = _mx_sender_from_message(message)
    command_text = _command_text_without_mentions(sender["body"])
    if command_text not in {"auto off", "auto on"}:
        return None
    return {
        "group_id": _as_str(group_id),
        "user_id": sender["user_id"],
        "display": sender["display"],
        "mode": command_text.split()[-1],
    }


def _synthetic_message_id():
    return int(time.time_ns() % 2_000_000_000)


def _onebot_action_response(data):
    payload = {
        "status": "ok",
        "retcode": 0,
        "data": {"message_id": _synthetic_message_id()},
    }
    if isinstance(data, dict) and "echo" in data:
        payload["echo"] = data.get("echo")
    return json.dumps(payload, ensure_ascii=False, separators=(",", ":"))


def _onebot_group_notice_event(self_id, group_id, text):
    message_id = _synthetic_message_id()
    payload = {
        "time": int(time.time()),
        "self_id": _json_number(self_id),
        "post_type": "message",
        "message_type": "group",
        "sub_type": "normal",
        "message_id": message_id,
        "group_id": _json_number(group_id),
        "user_id": _json_number(self_id),
        "message": [{"type": "text", "data": {"text": text}}],
        "raw_message": text,
        "font": 0,
        "sender": {
            "user_id": _json_number(self_id),
            "nickname": "转发机器人",
            "card": "转发机器人",
            "role": "member",
        },
    }
    return json.dumps(payload, ensure_ascii=False, separators=(",", ":"))


def _pylon_send_group_context(data):
    if not isinstance(data, dict):
        return None
    params = data.get("params")
    if not isinstance(params, dict):
        return None
    if data.get("action") != "send_group_msg" and params.get("message_type") != "group":
        return None
    group_id = params.get("group_id")
    if group_id is None:
        return None
    sender = _mx_sender_from_message(params.get("message"))
    return {"group_id": _as_str(group_id), **sender}


def matrix_trigger_payload_from_context(context, message_id, self_id):
    if not isinstance(context, dict):
        return None
    group_id = _as_str(context.get("group_id")).strip()
    body = _as_str(context.get("body"))
    message_id = _as_str(message_id).strip()
    if not group_id or not message_id:
        return None
    # Media with no caption still needs attribution, without a synthetic command.
    identity_verified = bool(context.get("internal") and context.get("user_id"))
    return {
        "group_id": group_id,
        "message_id": message_id,
        "self_id": _as_str(self_id).strip(),
        "display": _as_str(context.get("display")).strip() or "Matrix",
        "user_id": _as_str(context.get("user_id")).strip() if identity_verified else "",
        "body": body,
        **({"record_only": True} if not body.strip() else {}),
        "identity_verified": identity_verified,
    }


async def _notify_astrbot_matrix_trigger(context, message_id, self_id):
    if not ASTRBOT_MX_TRIGGER_HOST:
        return False
    payload = matrix_trigger_payload_from_context(context, message_id, self_id)
    if payload is None:
        return False
    for attempt in range(3):
        writer = None
        try:
            reader, writer = await asyncio.wait_for(
                asyncio.open_connection(ASTRBOT_MX_TRIGGER_HOST, ASTRBOT_MX_TRIGGER_PORT),
                timeout=ASTRBOT_MX_TRIGGER_TIMEOUT,
            )
            writer.write((json.dumps(payload, ensure_ascii=False, separators=(",", ":")) + "\n").encode("utf-8"))
            await asyncio.wait_for(writer.drain(), timeout=ASTRBOT_MX_TRIGGER_TIMEOUT)
            response_raw = await asyncio.wait_for(reader.readline(), timeout=ASTRBOT_MX_TRIGGER_TIMEOUT)
            response = json.loads(response_raw.decode("utf-8")) if response_raw else {}
            if response.get("ok"):
                log.info("forwarded Matrix trigger to AstrBot (group %s)", payload["group_id"])
                return True
            raise RuntimeError(_as_str(response.get("error") or "empty response"))
        except Exception as exc:
            if attempt == 2:
                log.warning("failed to forward Matrix trigger to AstrBot: %s", exc)
                return False
            await asyncio.sleep(0.5 * (attempt + 1))
        finally:
            if writer is not None:
                writer.close()
                try:
                    await writer.wait_closed()
                except Exception:
                    pass
    return False


def _consume_background_task(task):
    try:
        task.result()
    except asyncio.CancelledError:
        return
    except Exception:
        log.exception("Matrix trigger forwarding task failed")


def prefix_manual_self_message_for_pylon(msg, self_id=""):
    return msg


def prefix_pylon_send_for_napcat(msg):
    return format_pylon_send_for_napcat(msg)


def _format_legacy_manual_self_message_for_pylon(msg, self_id=""):
    try:
        data = json.loads(msg)
    except (TypeError, json.JSONDecodeError):
        return msg
    if not isinstance(data, dict):
        return msg
    if _napcat_message_signature(data, self_id) is None:
        return msg

    message = data.get("message")
    if isinstance(message, str):
        data["message"] = _format_mx_sender_text(message)
    elif isinstance(message, list):
        _format_mx_sender_segments(message)
    raw_message = data.get("raw_message")
    if isinstance(raw_message, str):
        data["raw_message"] = _format_mx_sender_text(raw_message)
    return json.dumps(data, ensure_ascii=False, separators=(",", ":"))


def _prune_recent_sends(now=None):
    now = time.monotonic() if now is None else now
    while RECENT_PYLON_SENDS and (
        now - RECENT_PYLON_SENDS[0]["time"] > RECENT_SEND_TTL
        or len(RECENT_PYLON_SENDS) > RECENT_SEND_MAX
    ):
        RECENT_PYLON_SENDS.popleft()


def _prune_suppressed_message_ids(now=None):
    now = time.monotonic() if now is None else now
    while SUPPRESSED_MESSAGE_IDS and now - SUPPRESSED_MESSAGE_IDS[0][0] > RECENT_SEND_TTL:
        SUPPRESSED_MESSAGE_IDS.popleft()


def _remember_suppressed_message_id(message_id):
    if message_id is None:
        return
    SUPPRESSED_MESSAGE_IDS.append((time.monotonic(), message_id))
    _prune_suppressed_message_ids()


def _is_suppressed_message_id(message_id):
    if message_id is None:
        return False
    _prune_suppressed_message_ids()
    for _, suppressed_id in SUPPRESSED_MESSAGE_IDS:
        if message_id == suppressed_id:
            return True
    return False


def track_pylon_send(msg, matrix_context=None, self_id=""):
    try:
        data = json.loads(msg)
    except (TypeError, json.JSONDecodeError):
        return
    sig = _pylon_send_signature(data)
    if sig is None:
        return
    RECENT_PYLON_SENDS.append({
        "time": time.monotonic(),
        "signature": sig,
        "echo": data.get("echo"),
        "message_id": None,
        "matrix_context": matrix_context,
        "self_id": _as_str(self_id),
        "matrix_trigger_forwarded": False,
    })
    _prune_recent_sends()


def _track_pylon_send_response(data):
    echo = data.get("echo")
    message_id = _message_id_from_response(data)
    if echo is None or message_id is None:
        return
    _prune_recent_sends()
    for item in reversed(RECENT_PYLON_SENDS):
        if item.get("echo") == echo:
            item["message_id"] = message_id
            if item.get("matrix_context") and not item.get("matrix_trigger_forwarded"):
                item["matrix_trigger_forwarded"] = True
                task = asyncio.create_task(
                    _notify_astrbot_matrix_trigger(
                        item["matrix_context"],
                        message_id,
                        item.get("self_id", ""),
                    )
                )
                task.add_done_callback(_consume_background_task)
            return


def _consume_recent_pylon_send(sig, message_id):
    _prune_recent_sends()
    if message_id is not None:
        for index, item in enumerate(RECENT_PYLON_SENDS):
            if item.get("message_id") == message_id:
                del RECENT_PYLON_SENDS[index]
                return "message_id"

    if sig is not None:
        for index, item in enumerate(RECENT_PYLON_SENDS):
            if item.get("signature") == sig:
                del RECENT_PYLON_SENDS[index]
                return "signature"
    return None


def should_forward_from_napcat(msg, self_id=""):
    try:
        data = json.loads(msg)
    except (TypeError, json.JSONDecodeError):
        return True
    if not isinstance(data, dict):
        return True
    echo = data.get("echo")
    if isinstance(echo, str) and echo.startswith(HB_ECHO_PREFIX):
        return False

    _track_pylon_send_response(data)
    sig = _napcat_message_signature(data, self_id)
    if sig is None:
        return True

    message_id = _message_id_from_event(data)
    if _is_suppressed_message_id(message_id):
        log.info("dropped duplicate self echo from pylon send (%s %s)", sig[0], sig[1])
        return False

    match_type = _consume_recent_pylon_send(sig, message_id)
    if match_type is not None:
        _remember_suppressed_message_id(message_id)
        log.info("dropped self echo from pylon send (%s %s via %s)", sig[0], sig[1], match_type)
        return False
    return True


async def pump(src, dst, tag, should_forward=lambda _msg: True, before_send=None, transform=None):
    try:
        async for msg in src:
            if not should_forward(msg):
                log.debug(f"[{tag}] dropped message")
                continue
            outgoing = transform(msg) if transform else msg
            if before_send:
                before_send(outgoing)
            await dst.send(outgoing)
        return PumpResult.CLOSED
    except Exception as e:
        log.info(f"[{tag}] ended: {e}")
        return PumpResult.ERROR


def _matrix_history_request(data, self_id):
    """Rebuild native QQ nodes from a Sable forward of a bridge transcript."""
    params = data.get("params") or {}
    if data.get("action") != "send_msg" or params.get("pylon_history") is not True:
        return None
    segments = params.get("message")
    if not self_id or not isinstance(segments, list) or not segments:
        return None
    if any(s.get("type") not in {"text", "face", "image"} for s in segments):
        return None
    if segments[0].get("type") != "text":
        return None
    sender = _mx_sender_from_text(segments[0]["data"]["text"])
    title = "合并转发的聊天记录\n"
    if not sender["body"].startswith(title):
        return None
    kind = params.get("message_type")
    if kind not in {"private", "group"}:
        return None
    target = "group_id" if kind == "group" else "user_id"
    selection = params.get("pylon_selection")
    if selection is not None:
        if not isinstance(selection, list) or not 2 <= len(selection) <= 100:
            return None
        nodes = []
        for row in selection:
            if not isinstance(row, dict):
                return None
            content = row.get("content")
            if not isinstance(content, list) or not content or any(
                not isinstance(seg, dict) or seg.get("type") not in {"text", "image"}
                for seg in content
            ):
                return None
            name = str(row.get("name") or sender["display"]).strip()[:64]
            nodes.append({"type": "node", "data": {
                "uin": str(self_id), "name": name or "Matrix", "content": content,
            }})
    else:
        nodes = _history_rows(segments, sender, title, self_id)
        if not nodes:
            return None
    return {**data, "action": f"send_{kind}_forward_msg",
            "params": {target: params[target], "messages": nodes,
                       "source": sender["display"] + " 转发的聊天记录"}}


def _history_rows(segments, sender, title, self_id):
    # Split the text runs only. A native face belongs to its position on
    # the current line, including when it is the entire message.
    rows = [[]]
    for index, seg in enumerate(segments):
        if seg["type"] in {"face", "image"}:
            rows[-1].append(seg)
            continue
        text = sender["body"][len(title):] if index == 0 else seg["data"]["text"]
        for n, line in enumerate(text.split("\n")):
            if n:
                rows.append([])
            if line:
                rows[-1].append({"type": "text", "data": {"text": line}})
    nodes = []
    for row in rows:
        name, sep, text = ("", "", "")
        if row and row[0]["type"] == "text":
            name, sep, text = row[0]["data"]["text"].partition("：")
        if not sep or not name.strip() or len(name.encode()) > 128:
            if not nodes:
                return None
            nodes[-1]["data"]["content"].append({"type": "text", "data": {"text": "\n"}})
            nodes[-1]["data"]["content"].extend(row)
            continue
        content = row[1:]
        if text:
            content.insert(0, {"type": "text", "data": {"text": text}})
        if not content or len(nodes) >= 100:
            return None
        nodes.append({"type": "node", "data": {
            "uin": str(self_id), "name": name.strip(), "content": content,
        }})
    return nodes


async def pump_pylon_to_napcat(pylon_ws, napcat_ws, self_id):
    try:
        async for msg in pylon_ws:
            try:
                data = json.loads(msg)
            except (TypeError, json.JSONDecodeError):
                track_pylon_send(msg)
                await napcat_ws.send(msg)
                continue

            command = extract_auto_forward_command(data)
            if command:
                notice = apply_auto_forward_command(
                    command["group_id"],
                    command["user_id"],
                    command["display"],
                    command["mode"],
                )
                await pylon_ws.send(_onebot_action_response(data))
                await pylon_ws.send(_onebot_group_notice_event(self_id, command["group_id"], notice))
                continue

            context = _pylon_send_group_context(data)
            if context and is_auto_forward_disabled(context["group_id"], context["user_id"]):
                await pylon_ws.send(_onebot_action_response(data))
                log.info(
                    "suppressed Matrix->QQ auto forward (%s %s)",
                    context["group_id"],
                    context["user_id"],
                )
                continue

            card = _matrix_history_request(data, self_id)
            if isinstance(data.get("params"), dict) and data["params"].get("pylon_selection") is not None and not card:
                # Do not send an empty transcript header on malformed input.
                await pylon_ws.send(json.dumps({"status": "failed", "retcode": 1400, "echo": data.get("echo")}))
                continue
            if card:
                # Track the original echo, but never run quoted commands via AstrBot.
                history_owner = {**context, "body": ""} if context else None
                track_pylon_send(msg, matrix_context=history_owner, self_id=self_id)
                await napcat_ws.send(json.dumps(card, ensure_ascii=False, separators=(",", ":")))
                continue
            outgoing = format_pylon_send_for_napcat(msg)
            track_pylon_send(outgoing, matrix_context=context, self_id=self_id)
            await napcat_ws.send(outgoing)
        return PumpResult.CLOSED
    except Exception as e:
        log.info(f"[pylon->napcat] ended: {e}")
        return PumpResult.ERROR


async def relay_until_closed(napcat_ws, pylon_ws, self_id):
    napcat_task = asyncio.create_task(
        pump(
            napcat_ws,
            pylon_ws,
            "napcat->pylon",
            lambda msg: should_forward_from_napcat(msg, self_id),
            transform=lambda msg: transform_napcat_event_for_pylon(msg, self_id),
        )
    )
    pylon_task = asyncio.create_task(
        pump_pylon_to_napcat(pylon_ws, napcat_ws, self_id)
    )
    tasks = {
        napcat_task: "napcat_closed",
        pylon_task: "pylon_closed",
    }
    results = {}
    try:
        while tasks:
            done, _pending = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
            for task in done:
                label = tasks.pop(task)
                result = task.result()
                results[label] = result
                if label == "napcat_closed" or result == PumpResult.ERROR:
                    for pending in tasks:
                        pending.cancel()
                    await asyncio.gather(*tasks, return_exceptions=True)
                    return label
        if "napcat_closed" in results:
            return "napcat_closed"
        if "pylon_closed" in results:
            return "pylon_closed"
        return "closed"
    finally:
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.gather(*tasks, return_exceptions=True)


async def heartbeat(napcat_ws, self_id):
    """定期向 NapCat 发合法 OneBot API 请求保活"""
    while True:
        try:
            await napcat_ws.send(json.dumps({
                "action": "get_status",
                "params": {},
                "echo": f"{HB_ECHO_PREFIX}{self_id or 'unknown'}_{time.time_ns()}",
            }))
        except Exception as e:
            log.info(f"[hb] stopped: {e}")
            return
        await asyncio.sleep(HB_INTERVAL)


async def handle_napcat(napcat_ws):
    try:
        hdrs = napcat_ws.request.headers
    except AttributeError:
        hdrs = getattr(napcat_ws, "request_headers", {})
    auth = hdrs.get("Authorization", "")
    self_id = hdrs.get("X-Self-ID", "")
    log.info(f"NapCat in (X-Self-ID={self_id}, auth={'yes' if auth else 'no'}); dialing pylon")

    fwd = {}
    if auth:
        fwd["Authorization"] = auth
    if self_id:
        fwd["X-Self-ID"] = self_id

    hb_task = asyncio.create_task(heartbeat(napcat_ws, self_id))
    try:
        async with websockets.connect(
            PYLON_URL, additional_headers=fwd,
            ping_interval=20, ping_timeout=20, open_timeout=15,
            max_size=64 * 1024 * 1024,
        ) as pylon_ws:
            log.info("pylon connected; relaying")
            relay_result = await relay_until_closed(napcat_ws, pylon_ws, self_id)
            log.info("relay ended: %s", relay_result)
    except Exception as e:
        log.warning(f"pylon dial failed: {e}")
    finally:
        hb_task.cancel()
        log.info("session closed")


async def main():
    _load_self_group_names()
    log.info(f"relay :{LISTEN_PORT} -> {PYLON_URL} (heartbeat every {HB_INTERVAL}s)")
    async with websockets.serve(
        handle_napcat, "0.0.0.0", LISTEN_PORT,
        ping_interval=20, ping_timeout=60, max_size=None,
    ):
        await asyncio.Future()


if __name__ == "__main__":
    asyncio.run(main())
