from __future__ import annotations

import unittest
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


if __name__ == "__main__":
    unittest.main()
