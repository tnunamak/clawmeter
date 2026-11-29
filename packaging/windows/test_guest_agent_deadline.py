import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("qga_fixture", Path(__file__).with_name("qemu-guest-agent.py"))
qga = importlib.util.module_from_spec(spec)
spec.loader.exec_module(qga)


class DeadlineTest(unittest.TestCase):
    def test_finished_status_processed_past_outer_deadline_is_not_reported_as_in_budget(self):
        now = [100.0]
        calls = []

        def response(path, payload, *, timeout, deadline):
            command = payload["execute"]
            calls.append((command, timeout, deadline))
            if command == "guest-exec":
                now[0] += 1
                return {"return": {"pid": 42}}
            now[0] += 2.01
            return {"return": {"exited": True, "exitcode": 0}}

        with patch.object(qga.time, "monotonic", side_effect=lambda: now[0]), patch.object(qga, "qga_call", side_effect=response):
            with self.assertRaisesRegex(TimeoutError, r"guest pid 42"):
                qga.guest_exec(Path("fixture.sock"), ["inert-fixture"], 3)
        self.assertEqual(calls, [("guest-exec", 3, 103.0), ("guest-exec-status", 2, 103.0)])

    def test_pid_survives_late_parsing_of_launch_reply_without_relaunch(self):
        now = [200.0]

        def response(*args, **kwargs):
            now[0] = 203.01
            raise qga.DecodedReplyTimeout({"return": {"pid": 71}})

        with patch.object(qga.time, "monotonic", side_effect=lambda: now[0]), patch.object(qga, "qga_call", side_effect=response) as call:
            with self.assertRaisesRegex(TimeoutError, r"guest pid 71"):
                qga.guest_exec(Path("fixture.sock"), ["inert-fixture"], 3)
        self.assertEqual(call.call_count, 1)


if __name__ == "__main__":
    unittest.main()
