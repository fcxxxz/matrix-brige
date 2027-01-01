from __future__ import annotations

import unittest
import base64
import importlib.util
import asyncio
import json
import os
from pathlib import Path
from unittest.mock import AsyncMock, patch


MODULE_PATH = Path(os.environ.get("ONEBOT_RELAY_MODULE", Path(__file__).with_name("onebot_relay.py")))
SPEC = importlib.util.spec_from_file_location("onebot_relay", MODULE_PATH)
assert SPEC is not None and SPEC.loader is not None
relay = importlib.util.module_from_spec(SPEC)
with patch.dict(os.environ, {"MX_SELF_DISPLAY_NAME": "fcxxz", "MX_SELF_USER_ID": "@fcxxz:example.org"}):
    SPEC.loader.exec_module(relay)


class MatrixTriggerRelayTest(unittest.TestCase):
    def test_builds_trigger_payload_from_internal_matrix_identity(self):
        self.assertTrue(hasattr(relay, "matrix_trigger_payload_from_context"))
        context = relay._pylon_send_group_context(
            {
                "action": "send_group_msg",
                "params": {
                    "group_id": 123456,
                    "message": "【MX Alice|@alice:example.org】q help",
                },
            }
        )

        payload = relay.matrix_trigger_payload_from_context(
            context,
            message_id="778899",
            self_id="10001",
        )

        self.assertEqual(payload["group_id"], "123456")
        self.assertEqual(payload["message_id"], "778899")
        self.assertEqual(payload["self_id"], "10001")
        self.assertEqual(payload["display"], "Alice")
        self.assertEqual(payload["user_id"], "@alice:example.org")
        self.assertEqual(payload["body"], "q help")
        self.assertTrue(payload["identity_verified"])

    def test_visible_only_prefix_does_not_verify_matrix_identity(self):
        self.assertTrue(hasattr(relay, "matrix_trigger_payload_from_context"))
        context = relay._pylon_send_group_context(
            {
                "action": "send_group_msg",
                "params": {
                    "group_id": 123456,
                    "message": "【MX fcxxz】q 下线",
                },
            }
        )

        payload = relay.matrix_trigger_payload_from_context(
            context,
            message_id="112233",
            self_id="10001",
        )

        self.assertFalse(payload["identity_verified"])

    def test_fcxxz_visible_prefix(self):
        for original in ("你好", "【MX fcxxz】你好", "【MX fcxxz|@fcxxz:example.org】你好"):
            self.assertEqual(relay._format_mx_sender_text(original), "fcxxz：你好")
        self.assertEqual(relay._format_mx_sender_text("【MX Alice】你好"), "【MX Alice】你好")
        segments = [{"type": "image", "data": {"file": "example.png"}}]
        relay._format_mx_sender_segments(segments)
        self.assertEqual(segments[0]["data"]["text"], "fcxxz：")
        self.assertEqual(segments[1]["type"], "image")
        event = {"action": "send_group_msg", "params": {"group_id": 42, "message": [
            {"type": "reply", "data": {"id": "123"}},
            {"type": "text", "data": {"text": "【MX fcxxz|@fcxxz:example.org】你好"}},
        ]}}
        ctx = relay._pylon_send_group_context(event)
        self.assertEqual(ctx["user_id"], "@fcxxz:example.org")
        self.assertEqual(ctx["body"], "你好")
        sent = json.loads(relay.format_pylon_send_for_napcat(json.dumps(event)))
        self.assertEqual(sent["params"]["message"][1]["data"]["text"], "fcxxz：你好")
        self.assertEqual(sent["params"]["message"][0]["type"], "reply")

    def test_media_only_registers_sender_without_waking(self):
        for kind in ("image", "video", "file", "record", "face"):
            for prefix in ("", "【MX Alice|@alice:example.org】"):
                parts = [{"type": kind, "data": {}}]
                if prefix:
                    parts.insert(0, {"type": "text", "data": {"text": prefix}})
                ctx = relay._pylon_send_group_context({
                    "action": "send_group_msg",
                    "params": {"group_id": 42, "message": parts},
                })
                payload = relay.matrix_trigger_payload_from_context(ctx, "123", "77")
                self.assertTrue(payload["record_only"])
                self.assertEqual(payload["identity_verified"], bool(prefix))
                self.assertEqual(payload["body"], "")
                self.assertEqual(payload["user_id"], "@alice:example.org" if prefix else "")
        self.assertIsNone(relay.matrix_trigger_payload_from_context(ctx, "", "77"))
        ctx["body"] = "q help"
        self.assertFalse(relay.matrix_trigger_payload_from_context(ctx, "124", "77").get("record_only"))

    def test_qq_visible_text_does_not_leak_matrix_user_id(self):
        formatted = relay._format_mx_sender_text(
            "【MX Alice|@alice:example.org】hello"
        )

        self.assertEqual(formatted, "【MX Alice】hello")


class MatrixTriggerRelayAsyncTest(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        relay.RECENT_PYLON_SENDS.clear()

    async def test_success_response_forwards_each_matrix_message_once(self):
        context = {
            "group_id": "123456",
            "display": "Alice",
            "user_id": "@alice:example.org",
            "body": "q help",
            "internal": True,
        }
        request = json.dumps(
            {
                "action": "send_group_msg",
                "params": {"group_id": 123456, "message": "【MX Alice】q help"},
                "echo": "matrix-echo-1",
            }
        )
        relay.track_pylon_send(request, matrix_context=context, self_id="10001")

        notify = AsyncMock(return_value=True)
        with patch.object(relay, "_notify_astrbot_matrix_trigger", notify):
            response = {
                "echo": "matrix-echo-1",
                "data": {"message_id": 778899},
            }
            relay._track_pylon_send_response(response)
            await asyncio.sleep(0)
            relay._track_pylon_send_response(response)
            await asyncio.sleep(0)

        notify.assert_awaited_once_with(context, "778899", "10001")




class NativeHistoryTest(unittest.IsolatedAsyncioTestCase):
    async def test_sable_selection_card(self):
        rows = [{"name": "", "content": [{"type": "text", "data": {"text": text}}]}
                for text in ("第一条", "第二条\n含换行", "q help", "末条：内容")]
        req = {"action": "send_msg", "echo": "batch", "params": {
            "message_type": "group", "group_id": "42", "pylon_history": True,
            "pylon_selection": rows, "message": [{"type": "text", "data": {
                "text": "【MX Alice|@alice:example.org】合并转发的聊天记录\n"}}]}}
        async def events():
            yield json.dumps(req)
        relay.RECENT_PYLON_SENDS.clear()
        socket = AsyncMock()
        with patch.object(relay, "_notify_astrbot_matrix_trigger", AsyncMock()) as notify:
            await relay.pump_pylon_to_napcat(events(), socket, "77")
            card = json.loads(socket.send.await_args.args[0])
            self.assertEqual(card["action"], "send_group_forward_msg")
            self.assertEqual(card["echo"], "batch")
            nodes = card["params"]["messages"]
            self.assertEqual([node["data"]["content"] for node in nodes], [row["content"] for row in rows])
            self.assertEqual([node["data"]["name"] for node in nodes], ["Alice"] * 4)
            relay._track_pylon_send_response({"echo": "batch", "data": {"message_id": 92}})
            await asyncio.sleep(0)
            notify.assert_awaited_once()
            ctx = notify.await_args.args[0]
            self.assertTrue(relay.matrix_trigger_payload_from_context(ctx, "92", "77")["record_only"])
        req["params"]["pylon_selection"] = []
        self.assertIsNone(relay._matrix_history_request(req, "77"))

    async def test_group_card(self):
        msg = {"action":"send_msg","echo":"test","params":{"message_type":"group","group_id":"37","message":[
            {"type":"text","data":{"text":"【MX Alice|@alice:example.org】合并转发的聊天记录\n甲：你好\n第二行\n乙："}},
            {"type":"face","data":{"id":"78"}}
        ]}}
        self.assertIsNone(relay._matrix_history_request(msg,"10001"))
        msg["params"]["pylon_history"]=True
        card=relay._matrix_history_request(msg,"10001")
        self.assertEqual(card["action"],"send_group_forward_msg")
        self.assertEqual(card["params"]["group_id"],"37")
        self.assertNotIn("@alice",json.dumps(card))
        self.assertEqual(card["echo"],"test")
        nodes=card["params"]["messages"]
        self.assertEqual(len(nodes),2)
        self.assertEqual(nodes[1]["data"]["content"][0]["type"],"face")
        self.assertEqual(relay._message_text(nodes[0]["data"]["content"]),"你好\n第二行")

    async def test_real_replay(self):
        path=os.environ.get("QQ_CARD_FIXTURES")
        if not path:
            self.skipTest("optional local replay")
        requests=(Path(path)/"replay5.requests").read_text().splitlines()
        self.assertEqual(len(requests),5)
        async def events():
            for n,req in enumerate(requests):
                yield json.dumps(dict(json.loads(req),echo=str(n)))
        socket=AsyncMock()
        relay.RECENT_PYLON_SENDS.clear()
        with patch.object(relay,"_notify_astrbot_matrix_trigger",AsyncMock()) as notify:
            await relay.pump_pylon_to_napcat(events(),socket,"10001")
            self.assertEqual(socket.send.await_count,5)
            for n,call in enumerate(socket.send.await_args_list):
                obj=json.loads(call.args[0])
                self.assertEqual(obj["echo"],str(n))
                self.assertEqual(obj["params"]["user_id"],"1234")
                if n<2:
                    self.assertEqual(obj["action"],"send_private_forward_msg")
                    nodes=obj["params"]["messages"]
                    self.assertEqual([x["type"] for x in nodes],["node"]*3)
                    self.assertEqual([x["data"]["name"] for x in nodes],["晴"]*3)
                    for node, face in zip(nodes, ("267", "78", "264")):
                        item, = node["data"]["content"]
                        self.assertEqual(item["type"], "image")
                        raw = base64.b64decode(item["data"]["file"].removeprefix("base64://"), validate=True)
                        self.assertEqual(raw, (Path(path) / "qq-faces" / f"s{face}.png").read_bytes())
                else:
                    self.assertEqual(obj["action"],"send_msg")
                    self.assertEqual(obj["params"]["message"][-1]["data"]["id"],["267","78","264"][n-2])
                relay._track_pylon_send_response({"echo":str(n),"data":{"message_id":100+n}})
                self.assertFalse(relay.should_forward_from_napcat(json.dumps({"post_type":"message_sent","message_type":"private","target_id":"1234","user_id":"10001","message_id":100+n,"message":[{"type":"forward","data":{}}]}),"10001"))
            notify.assert_not_awaited()


if __name__ == "__main__":
    unittest.main()
