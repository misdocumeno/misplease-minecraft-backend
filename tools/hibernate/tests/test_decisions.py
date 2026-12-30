import sys
import unittest
from datetime import datetime, timezone
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from decisions import (  # noqa: E402
    freeze_blocker,
    maintenance_enabled,
    presence_age_seconds,
    redis_endpoint,
    render_metrics,
    server_is_empty,
    should_reclaim,
    tick_due,
)
import agent  # noqa: E402


class FreezeBlockerTest(unittest.TestCase):
    def test_all_clear(self):
        self.assertIsNone(
            freeze_blocker(
                deploy_pending=False,
                maintenance_on=False,
                backup_running=False,
                wake_requested=False,
                has_rcon_password=True,
            )
        )

    def test_each_refusal(self):
        base = dict(
            deploy_pending=False,
            maintenance_on=False,
            backup_running=False,
            wake_requested=False,
            has_rcon_password=True,
        )
        for key, expected in [
            ("deploy_pending", "deploy pending"),
            ("maintenance_on", "maintenance on"),
            ("backup_running", "backup running"),
            ("wake_requested", "wake requested"),
        ]:
            with self.subTest(key=key):
                self.assertEqual(freeze_blocker(**{**base, key: True}), expected)

    def test_no_rcon_password(self):
        self.assertEqual(
            freeze_blocker(
                deploy_pending=False,
                maintenance_on=False,
                backup_running=False,
                wake_requested=False,
                has_rcon_password=False,
            ),
            "no RCON password",
        )

    def test_deploy_wins_over_everything(self):
        self.assertEqual(
            freeze_blocker(
                deploy_pending=True,
                maintenance_on=True,
                backup_running=True,
                wake_requested=True,
                has_rcon_password=False,
            ),
            "deploy pending",
        )


class MaintenanceEnabledTest(unittest.TestCase):
    def test_bare_and_json_forms(self):
        for raw in ("1", "true", "ON", '{"enabled":true}', '{"enabled": true, "message":"x"}'):
            self.assertTrue(maintenance_enabled(raw), raw)
        for raw in (None, "", "0", "false", "off", '{"enabled":false}', "garbage"):
            self.assertFalse(maintenance_enabled(raw), raw)


class ReclaimTest(unittest.TestCase):
    def test_above_floor_reclaims(self):
        self.assertTrue(
            should_reclaim(
                memory_bytes=2484 * 1024 * 1024,
                floor_bytes=192 * 1024 * 1024,
                deploy_pending=False,
                backup_running=False,
            )
        )

    def test_at_or_below_floor_is_done(self):
        for memory in (192, 121):
            with self.subTest(memory=memory):
                self.assertFalse(
                    should_reclaim(
                        memory_bytes=memory * 1024 * 1024,
                        floor_bytes=192 * 1024 * 1024,
                        deploy_pending=False,
                        backup_running=False,
                    )
                )

    def test_pending_deploy_or_backup_never_reclaims(self):
        for key in ("deploy_pending", "backup_running"):
            with self.subTest(key=key):
                self.assertFalse(
                    should_reclaim(
                        memory_bytes=2484 * 1024 * 1024,
                        floor_bytes=192 * 1024 * 1024,
                        deploy_pending=key == "deploy_pending",
                        backup_running=key == "backup_running",
                    )
                )


class TickDueTest(unittest.TestCase):
    """The 2026-11-19 bug: with everything asleep the loop never ticked."""

    def test_awake_always_ticks(self):
        self.assertTrue(tick_due(sleeping=False, now=1.0, last_tick=1.0, poll_seconds=15))

    def test_sleeping_waits_for_the_poll(self):
        self.assertFalse(tick_due(sleeping=True, now=10.0, last_tick=0.0, poll_seconds=15))
        self.assertFalse(tick_due(sleeping=True, now=14.9, last_tick=0.0, poll_seconds=15))

    def test_sleeping_ticks_after_the_poll(self):
        self.assertTrue(tick_due(sleeping=True, now=15.0, last_tick=0.0, poll_seconds=15))
        self.assertTrue(tick_due(sleeping=True, now=99.0, last_tick=0.0, poll_seconds=15))


class PresenceEmptyTest(unittest.TestCase):
    def test_proxy_uses_overall_count_not_servers_map(self):
        busy = {"empty": False, "count": 2, "servers": {"main": 2}}
        self.assertFalse(server_is_empty("velocity", busy))
        self.assertFalse(server_is_empty("main", busy))
        self.assertTrue(server_is_empty("tech", busy))

    def test_proxy_empty_only_when_flag_and_count_agree(self):
        empty = {"empty": True, "count": 0, "servers": {}}
        self.assertTrue(server_is_empty("velocity", empty))
        self.assertFalse(server_is_empty("velocity", {"empty": True, "count": 1}))
        self.assertFalse(server_is_empty("velocity", {"empty": False, "count": 0}))
        self.assertFalse(server_is_empty("velocity", None))


class ContainerNameTest(unittest.TestCase):
    def test_proxy_maps_to_misplease_proxy(self):
        self.assertEqual(agent.container("velocity"), "misplease-proxy")
        self.assertEqual(agent.container("main"), "misplease-main")


class PresenceAgeTest(unittest.TestCase):
    """The idle timer is seeded from `updatedAt`; a bad parse postpones freezing."""

    NOW = datetime(2026, 11, 21, 12, 0, 0, tzinfo=timezone.utc)

    def test_nanosecond_timestamp_from_the_proxy(self):
        # velocity-presence writes Instant.toString(): 9 fractional digits + Z.
        # Sub-second precision survives; the rest is truncated, never ignored.
        self.assertAlmostEqual(
            119.876544,
            presence_age_seconds("2026-11-21T11:58:00.123456789Z", self.NOW),
            places=6,
        )

    def test_whole_seconds_with_z(self):
        self.assertEqual(60.0, presence_age_seconds("2026-11-21T11:59:00Z", self.NOW))

    def test_explicit_offset(self):
        self.assertEqual(60.0, presence_age_seconds("2026-11-21T08:59:00-03:00", self.NOW))

    def test_missing_timezone_is_utc(self):
        self.assertEqual(60.0, presence_age_seconds("2026-11-21T11:59:00", self.NOW))

    def test_future_timestamp_never_goes_negative(self):
        self.assertEqual(0.0, presence_age_seconds("2026-11-21T12:00:30Z", self.NOW))

    def test_garbage_is_zero_not_an_exception(self):
        for raw in ("", "not-a-date", "2026-13-40T99:99:99Z"):
            self.assertEqual(0.0, presence_age_seconds(raw, self.NOW))


class RedisEndpointTest(unittest.TestCase):
    """Credentials must never end up in argv (TimeoutExpired logs the command)."""

    def test_full_url(self):
        self.assertEqual(
            ("redis", 6379, "0", "s3cret"),
            redis_endpoint("redis://default:s3cret@redis:6379/0"),
        )

    def test_defaults_and_percent_encoding(self):
        self.assertEqual(
            ("cache.local", 6379, "2", "p@ss word/1"),
            redis_endpoint("redis://:p%40ss%20word%2F1@cache.local/2"),
        )

    def test_no_password(self):
        self.assertEqual(
            ("localhost", 6379, "0", None),
            redis_endpoint("redis://localhost"),
        )


class RedisCommandTest(unittest.TestCase):
    """Exercises agent.redis() end to end: a missing import here broke prod once."""

    def test_password_travels_in_redisauth_not_argv(self):
        import os
        from unittest import mock

        os.environ["REDIS_URL"] = "redis://default:s3cret@redis:6379/0"
        with mock.patch.object(agent.subprocess, "run") as run:
            run.return_value = mock.Mock(returncode=0, stdout="PONG\n", stderr="")
            self.assertEqual("PONG", agent.redis("PING"))

        cmd, kwargs = run.call_args
        self.assertNotIn("s3cret", " ".join(cmd[0]))
        self.assertEqual("s3cret", kwargs["env"]["REDISCLI_AUTH"])
        for flag in ("-h", "redis", "-p", "6379", "-n", "0", "PING"):
            self.assertIn(flag, cmd[0])


class RenderMetricsTest(unittest.TestCase):
    def test_renders_state_memory_and_counters(self):
        text = render_metrics(
            servers=["main", "tech"],
            asleep={"main": True, "tech": False},
            memory_bytes={"main": 128 * 1024 * 1024, "tech": None},
            freezes={"main": 3},
            wakes={"main": 2, "tech": 1},
            dry_run=False,
        )
        self.assertIn("# TYPE hibernate_asleep gauge\n", text)
        self.assertIn('hibernate_asleep{server="main"} 1', text)
        self.assertIn('hibernate_asleep{server="tech"} 0', text)
        self.assertIn('hibernate_memory_current_bytes{server="main"} 134217728', text)
        # A failed read is omitted instead of reported as 0 bytes.
        self.assertNotIn('hibernate_memory_current_bytes{server="tech"}', text)
        self.assertIn('hibernate_freezes_total{server="main"} 3', text)
        self.assertIn('hibernate_freezes_total{server="tech"} 0', text)
        self.assertIn('hibernate_wakes_total{server="main"} 2', text)
        self.assertIn('hibernate_wakes_total{server="tech"} 1', text)
        self.assertIn("hibernate_dry_run 0", text)
        self.assertTrue(text.endswith("\n"))
        self.assertNotIn("\n\n", text)

    def test_dry_run_flag_and_label_escaping(self):
        text = render_metrics(
            servers=['we"ird\\name'],
            asleep={},
            memory_bytes={},
            freezes={},
            wakes={},
            dry_run=True,
        )
        self.assertIn('hibernate_asleep{server="we\\"ird\\\\name"} 0', text)
        self.assertIn("hibernate_dry_run 1", text)
        self.assertNotIn('hibernate_memory_current_bytes{', text)


class AgentMetricsTest(unittest.TestCase):
    def test_metrics_text_uses_published_state_and_counters(self):
        from unittest import mock

        with (
            mock.patch.object(agent, "SERVERS", ["main", "tech"]),
            mock.patch.object(agent, "published", {"main": "asleep", "tech": "awake"}),
            mock.patch.object(agent, "freezes", {"main": 1}),
            mock.patch.object(agent, "wakes", {}),
            mock.patch.object(agent, "memory_current", return_value=None),
            mock.patch.object(agent, "DRY_RUN", False),
        ):
            text = agent.metrics_text()
        self.assertIn('hibernate_asleep{server="main"} 1', text)
        self.assertIn('hibernate_asleep{server="tech"} 0', text)
        self.assertIn('hibernate_freezes_total{server="main"} 1', text)


if __name__ == "__main__":
    unittest.main()
