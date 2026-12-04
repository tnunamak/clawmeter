import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("guest_agent", Path(__file__).with_name("qemu-guest-agent.py"))
agent = importlib.util.module_from_spec(spec)
spec.loader.exec_module(agent)


class GuestStatusFlagTest(unittest.TestCase):
    def test_non_boolean_exited_does_not_report_a_success(self):
        replies = [{"return": {"pid": 42}}, {"return": {"exited": "false", "exitcode": 0}}]
        with patch.object(agent, "qga_call", side_effect=replies):
            with self.assertRaisesRegex(RuntimeError, "invalid guest status reply"):
                agent.guest_exec(Path("fixture.sock"), ["fixture"], 2)


if __name__ == "__main__":
    unittest.main()
