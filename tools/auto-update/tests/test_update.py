"""Offline tests for the protocol-gated auto-update policy (no network, no node)."""

from __future__ import annotations

import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import update  # noqa: E402

DESIRED = """# synthetic
server:
  source: papermc
  id: velocity
  version: "4.4.1"

plugins:
  - name: LimboAPI
    source: github
    version: "dev-build"
"""

GATE = """# synthetic
max-protocol = 779
"""

LOCK = """server:
  name: velocity
  version: 4.4.1+1
plugins:
  - name: ViaVersion
    version: 5.13.2
  - name: ViaBackwards
    version: 5.13.2
"""


class AutoUpdatePolicyTest(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.root = Path(self._tmp.name)
        self.gate = self.root / "status.toml"
        self.desired = self.root / "plugins.yml"
        self.gate.write_text(GATE, encoding="utf-8")
        self.desired.write_text(DESIRED, encoding="utf-8")
        self.output = self.root / "github-output.txt"
        self.output.write_text("", encoding="utf-8")

        self.calls: list[tuple[Path, Path, list[str], str | None]] = []
        self.patches = [
            mock.patch.object(update, "GATE_STATUS", self.gate),
            mock.patch.object(update, "VELOCITY_DESIRED", self.desired),
            mock.patch.object(update, "VELOCITY_LOCK", self.root / "velocity-lock.yml"),
            mock.patch.object(update, "MAIN_LOCK", self.root / "main-lock.yml"),
            mock.patch.object(update, "TECH_LOCK", self.root / "tech-lock.yml"),
            mock.patch.object(update, "run_plugin_lock", side_effect=lambda *args: self.calls.append(args)),
            mock.patch.dict(os.environ, {"GITHUB_OUTPUT": str(self.output)}),
        ]
        for patcher in self.patches:
            patcher.start()
            self.addCleanup(patcher.stop)

    def _set_latest(
        self,
        velocity: str,
        via: str,
        protocol: int | None,
        *,
        velocity_protocol: int = 999,
        failed: bool = False,
    ) -> None:
        patches = [
            mock.patch.object(update, "latest_velocity", return_value=velocity),
            mock.patch.object(
                update,
                "latest_modrinth_release",
                return_value={"version_number": via, "game_versions": ["26.4.1", "26.5"]},
            ),
            mock.patch.object(update, "max_protocol_for", return_value=protocol),
            mock.patch.object(update, "velocity_max_protocol", return_value=velocity_protocol),
            mock.patch.object(update, "images_auto_update_failed", return_value=failed),
            mock.patch.object(update, "auto_update_branch_has_target", return_value=False),
        ]
        for patcher in patches:
            patcher.start()
            self.addCleanup(patcher.stop)

    def test_same_protocol_is_noop_even_with_newer_releases(self) -> None:
        self._set_latest("9.9.9", "9.9.9", 779)
        with mock.patch.object(update, "lock_versions", return_value={"ViaVersion": "5.13.2", "ViaBackwards": "5.13.2"}):
            self.assertEqual(update.main(), 0)
        self.assertEqual(self.calls, [])
        self.assertIn('version: "4.4.1"', self.desired.read_text(encoding="utf-8"))
        self.assertIn("max-protocol = 779", self.gate.read_text(encoding="utf-8"))
        self.assertEqual(self.output.read_text(encoding="utf-8"), "summary=\n")

    def test_lower_or_missing_protocol_is_noop(self) -> None:
        for protocol in (778, None):
            with self.subTest(protocol=protocol):
                self.calls.clear()
                self._set_latest("9.9.9", "9.9.9", protocol)
                self.assertEqual(update.main(), 0)
                self.assertEqual(self.calls, [])
                self.assertIn("max-protocol = 779", self.gate.read_text(encoding="utf-8"))

    def test_new_protocol_updates_gate_and_all_three_locks(self) -> None:
        self._set_latest("4.5.0", "5.14.0", 780)
        with mock.patch.object(
            update,
            "lock_versions",
            return_value={"ViaVersion": "5.13.2", "ViaBackwards": "5.13.2"},
        ):
            self.assertEqual(update.main(), 0)
        self.assertIn("max-protocol = 780", self.gate.read_text(encoding="utf-8"))
        self.assertIn('version: "4.5.0"', self.desired.read_text(encoding="utf-8"))
        self.assertEqual(
            [(Path(c[0]), Path(c[1]), c[2]) for c in self.calls],
            [
                (self.desired, self.root / "velocity-lock.yml", ["velocity"]),
                (update.ROOT / "infra" / "minecraft" / "main" / "plugins.yml", self.root / "main-lock.yml", ["ViaVersion", "ViaBackwards"]),
                (update.ROOT / "infra" / "minecraft" / "tech" / "plugins.yml", self.root / "tech-lock.yml", ["ViaVersion", "ViaBackwards"]),
            ],
        )
        summary = self.output.read_text(encoding="utf-8")
        self.assertIn("summary=velocity 4.5.0, via 5.14.0/5.14.0, gate 780", summary)

    def test_new_protocol_with_current_locks_only_bumps_gate(self) -> None:
        self._set_latest("4.4.1", "5.13.2", 780)
        with mock.patch.object(
            update,
            "lock_versions",
            return_value={"ViaVersion": "5.13.2", "ViaBackwards": "5.13.2"},
        ):
            self.assertEqual(update.main(), 0)
        self.assertIn("max-protocol = 780", self.gate.read_text(encoding="utf-8"))
        self.assertEqual(self.calls, [])
        self.assertIn("summary=gate 780", self.output.read_text(encoding="utf-8"))

    def test_velocity_without_new_protocol_is_noop(self) -> None:
        self._set_latest("4.5.0", "5.14.0", 780, velocity_protocol=779)
        with mock.patch.object(
            update,
            "lock_versions",
            return_value={"ViaVersion": "5.13.2", "ViaBackwards": "5.13.2"},
        ):
            self.assertEqual(update.main(), 0)
        self.assertEqual(self.calls, [])
        self.assertIn('version: "4.4.1"', self.desired.read_text(encoding="utf-8"))
        self.assertIn("max-protocol = 779", self.gate.read_text(encoding="utf-8"))

    def test_failed_images_allows_retry_on_newer_release(self) -> None:
        self._set_latest("4.4.2", "5.13.2", 779, failed=True)
        with mock.patch.object(
            update,
            "lock_versions",
            return_value={"ViaVersion": "5.13.2", "ViaBackwards": "5.13.2"},
        ):
            self.assertEqual(update.main(), 0)
        self.assertIn('version: "4.4.2"', self.desired.read_text(encoding="utf-8"))
        self.assertIn("max-protocol = 779", self.gate.read_text(encoding="utf-8"))
        self.assertEqual(
            [(Path(c[0]), Path(c[1]), c[2]) for c in self.calls],
            [(self.desired, self.root / "velocity-lock.yml", ["velocity"])],
        )
        self.assertIn("summary=velocity 4.4.2", self.output.read_text(encoding="utf-8"))

    def test_failed_images_with_no_newer_release_is_noop(self) -> None:
        self._set_latest("4.4.1", "5.13.2", 779, failed=True)
        with mock.patch.object(
            update,
            "lock_versions",
            return_value={"ViaVersion": "5.13.2", "ViaBackwards": "5.13.2"},
        ):
            self.assertEqual(update.main(), 0)
        self.assertEqual(self.calls, [])
        self.assertEqual(self.output.read_text(encoding="utf-8"), "summary=\n")

    def test_branch_already_has_target_is_noop(self) -> None:
        self._set_latest("4.5.0", "5.14.0", 780)
        with mock.patch.object(update, "auto_update_branch_has_target", return_value=True):
            self.assertEqual(update.main(), 0)
        self.assertEqual(self.calls, [])
        self.assertIn('version: "4.4.1"', self.desired.read_text(encoding="utf-8"))
        self.assertIn("max-protocol = 779", self.gate.read_text(encoding="utf-8"))
        self.assertEqual(self.output.read_text(encoding="utf-8"), "summary=\n")

    def test_gate_helper_never_lowers(self) -> None:
        self.assertFalse(update.set_gate_max_protocol(self.gate, 778))
        self.assertIn("max-protocol = 779", self.gate.read_text(encoding="utf-8"))
        self.assertTrue(update.set_gate_max_protocol(self.gate, 780))
        self.assertIn("max-protocol = 780", self.gate.read_text(encoding="utf-8"))


class ParsingTest(unittest.TestCase):
    def test_parse_velocity_max_protocol_ignores_snapshots(self) -> None:
        source = """\
  MINECRAFT_26_3(777, "26.3"),
  MINECRAFT_26_4(778, "26.4"),
  MINECRAFT_26_4_1(779, "26.4.1"),
  MINECRAFT_26_5_SNAPSHOT(780, "26.5-snapshot");
"""
        self.assertEqual(update.parse_velocity_max_protocol(source), 779)

    def test_failed_auto_update_run_detection(self) -> None:
        def run(conclusion: str, message: str, status: str = "completed") -> dict:
            return {"status": status, "conclusion": conclusion, "head_commit": {"message": message}}

        self.assertFalse(update.is_failed_auto_update_run([]))
        self.assertTrue(
            update.is_failed_auto_update_run(
                [
                    run(None, "chore(auto-update): x", status="in_progress"),
                    run("failure", "chore(auto-update): velocity 4.5.0"),
                ]
            )
        )
        self.assertFalse(update.is_failed_auto_update_run([run("success", "chore(auto-update): x")]))
        self.assertFalse(update.is_failed_auto_update_run([run("failure", "fix: human commit")]))


if __name__ == "__main__":
    unittest.main()
