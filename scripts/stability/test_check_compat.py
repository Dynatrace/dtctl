#!/usr/bin/env python3
"""Tests for check_compat.py. Run: python3 -m unittest discover -s scripts/stability"""

import json
import os
import subprocess
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import check_compat as cc  # noqa: E402


def manifest(*rows):
    return "# header\n\n## Surface\n\n```\n" + "\n".join(rows) + "\n```\n"


def releases(base_version, head_version, release_as=None, minor_at_least=False):
    return cc.next_releases(cc.parse_version(base_version), cc.parse_version(head_version),
                            cc.parse_version(release_as) if release_as else None,
                            minor_at_least)


def findings(base_rows, head_rows, base_version, head_version, release_as=None):
    return cc.since_findings(
        cc.surface(manifest(*base_rows)),
        cc.surface(manifest(*head_rows)),
        cc.parse_version(base_version),
        releases(base_version, head_version, release_as),
    )


class SurfaceTest(unittest.TestCase):
    def test_parses_since_and_deprecation(self):
        s = cc.surface(manifest(
            "get widgets                   stable",
            "  --old                       stable  deprecated 0.38.0 → remove 0.40.0",
            "exec widget                   experimental  since 0.39.0",
            "  --wait                      experimental  since 0.40.0",
        ))
        self.assertEqual(s["get widgets"], ("stable", False, None, False, None))
        self.assertEqual(s["get widgets --old"],
                         ("stable", True, None, False, ("0.38.0", "0.40.0")))
        self.assertEqual(s["exec widget"], ("experimental", False, "0.39.0", False, None))
        self.assertEqual(s["exec widget --wait"],
                         ("experimental", False, "0.40.0", False, None))

    def test_parses_the_declared_tag(self):
        s = cc.surface(manifest(
            "(global)                      stable",
            "  --agent                     stable",
            "  --trace                     stable  (declared)",
            "get widgets                   stable",
            "  --limit                     stable  (declared)",
            "  --spill                     experimental  since 0.40.0  (declared)",
            "  --old                       stable  deprecated 0.38.0 → remove 0.40.0  (declared)",
        ))
        self.assertFalse(s["(global) --agent"][3])
        self.assertTrue(s["(global) --trace"][3])
        self.assertEqual(s["get widgets --limit"], ("stable", False, None, True, None))
        self.assertEqual(s["get widgets --spill"],
                         ("experimental", False, "0.40.0", True, None))
        self.assertEqual(s["get widgets --old"],
                         ("stable", True, None, True, ("0.38.0", "0.40.0")))

    def test_parses_a_schedule_with_a_replacement(self):
        s = cc.surface(manifest(
            "get widgets                   stable",
            "  --old                       stable  deprecated 0.46.0 → remove 0.48.0, use `--new`",
        ))
        self.assertEqual(s["get widgets --old"][4], ("0.46.0", "0.48.0"))


class FlagWithdrawalTest(unittest.TestCase):
    """A stable flag leaves only through a deprecation recorded on the base."""

    def check(self, base, head):
        return cc.withdrawal_findings(cc.surface(manifest(*base)),
                                      cc.surface(manifest(*head)))

    def test_removing_a_flag_deprecated_on_the_base_passes(self):
        removed, _, demoted = self.check(
            ["get widgets                   stable",
             "  --old                       stable  deprecated 0.46.0 → remove 0.48.0, use `--new`",
             "  --new                       stable  (declared)"],
            ["get widgets                   stable",
             "  --new                       stable  (declared)"])
        self.assertEqual((removed, demoted), ([], []))

    def test_removing_a_deprecated_global_flag_passes(self):
        removed, _, _ = self.check(
            ["(global)                      stable",
             "  --old                       stable  deprecated 0.46.0 → remove 0.48.0"],
            ["(global)                      stable"])
        self.assertEqual(removed, [])

    def test_removing_an_undeprecated_flag_is_refused(self):
        removed, _, _ = self.check(
            ["get widgets                   stable",
             "  --old                       stable"],
            ["get widgets                   stable"])
        self.assertEqual(removed, ["get widgets --old"])

    def test_a_deprecated_sibling_does_not_cover_another_flag(self):
        removed, _, _ = self.check(
            ["get widgets                   stable",
             "  --keep                      stable",
             "  --old                       stable  deprecated 0.46.0 → remove 0.48.0"],
            ["get widgets                   stable"])
        self.assertEqual(removed, ["get widgets --keep"])

    def test_deprecating_a_flag_is_not_a_demotion(self):
        removed, _, demoted = self.check(
            ["get widgets                   stable",
             "  --old                       stable"],
            ["get widgets                   stable",
             "  --old                       stable  deprecated 0.48.0 → remove 0.50.0"])
        self.assertEqual((removed, demoted), ([], []))

    def test_removing_a_deprecated_command_takes_its_flags(self):
        removed, _, _ = self.check(
            ["get gadgets                   stable",
             "get widgets                   stable  deprecated 0.46.0 → remove 0.48.0",
             "  --limit                     stable"],
            ["get gadgets                   stable"])
        self.assertEqual(removed, [])

    def test_a_deprecated_command_that_stays_does_not_cover_its_flags(self):
        removed, _, _ = self.check(
            ["get widgets                   stable  deprecated 0.46.0 → remove 0.48.0",
             "  --limit                     stable"],
            ["get widgets                   stable  deprecated 0.46.0 → remove 0.48.0"])
        self.assertEqual(removed, ["get widgets --limit"])

    def test_a_flag_deprecated_only_in_head_cannot_be_removed_in_the_same_change(self):
        # The base is what was announced; deprecating and removing at once
        # skips the release that both warns and works.
        removed, _, _ = self.check(
            ["get widgets                   stable",
             "  --old                       stable"],
            ["get widgets                   stable  deprecated 0.48.0 → remove 0.50.0"])
        self.assertEqual(removed, ["get widgets --old"])


class PrematureRemovalTest(unittest.TestCase):
    """A deprecated entry may leave only on its schedule."""

    def check(self, base, head, base_version="0.47.0", head_version="0.47.0",
              release_as=None):
        return cc.premature_removals(
            cc.surface(manifest(*base)), cc.surface(manifest(*head)),
            cc.parse_version(base_version),
            releases(base_version, head_version, release_as))

    @staticmethod
    def flag(schedule):
        return ["get widgets                   stable",
                "  --old                       stable  deprecated %s, use `--new`" % schedule]

    HEAD = ["get widgets                   stable"]

    def test_removal_after_the_scheduled_release_shipped_passes(self):
        # Removal planned in 0.48.0, which has shipped: whatever comes next is
        # later than the schedule.
        self.assertEqual(self.check(self.flag("0.45.0 → remove 0.48.0"), self.HEAD,
                                    "0.48.0", "0.48.0"), [])

    def test_removal_may_not_bet_on_the_next_release_being_a_minor(self):
        # The gap: on 0.47.0 the next release could be a fix-only 0.47.1, so a
        # removal scheduled for 0.48.0 would ship early.
        out = self.check(self.flag("0.45.0 → remove 0.48.0"), self.HEAD)
        self.assertEqual(len(out), 1)
        self.assertIn("as early as 0.47.1", out[0][1])

    def test_a_pinned_release_as_decides_the_shipping_release(self):
        base = self.flag("0.45.0 → remove 0.48.0")
        self.assertEqual(self.check(base, self.HEAD, release_as="0.48.0"), [])
        self.assertEqual(len(self.check(base, self.HEAD, release_as="0.47.1")), 1)

    def test_the_1_0_0_release_as_ships_removals_scheduled_for_it(self):
        base = self.flag("0.46.0 → remove 1.0.0")
        self.assertEqual(self.check(base, self.HEAD, "0.48.0", "0.48.0", "1.0.0"), [])
        self.assertEqual(len(self.check(base, self.HEAD, "0.48.0", "0.48.0")), 1)

    def test_a_stale_release_as_is_ignored(self):
        # release-as left behind after the release it pinned shipped.
        base = self.flag("1.0.0 → remove 1.2.0")
        self.assertEqual(len(self.check(base, self.HEAD, "1.1.0", "1.1.0", "1.0.0")), 1)
        self.assertEqual(self.check(base, self.HEAD, "1.2.0", "1.2.0", "1.0.0"), [])

    def test_after_1_0_the_same_rules_hold(self):
        base = self.flag("1.0.0 → remove 1.2.0")
        self.assertEqual(len(self.check(base, self.HEAD, "1.1.0", "1.1.0")), 1)
        self.assertEqual(self.check(base, self.HEAD, "1.1.0", "1.2.0"), [])
        self.assertEqual(self.check(base, self.HEAD, "1.1.0", "2.0.0"), [])

    def test_a_feat_on_the_base_rules_out_the_patch(self):
        # On 0.47.0 with a feat already merged, release-please cuts 0.48.0
        # next, so the removal scheduled for it keeps its date.
        base = self.flag("0.45.0 → remove 0.48.0")
        floor = releases("0.47.0", "0.47.0", minor_at_least=True)
        out = cc.premature_removals(cc.surface(manifest(*base)), cc.surface(manifest(*self.HEAD)),
                                    cc.parse_version("0.47.0"), floor)
        self.assertEqual(out, [])
        out = cc.premature_removals(cc.surface(manifest(*self.flag("0.45.0 → remove 0.49.0"))),
                                    cc.surface(manifest(*self.HEAD)),
                                    cc.parse_version("0.47.0"), floor)
        self.assertEqual(len(out), 1)
        self.assertIn("removed in 0.48.0", out[0][1])

    def test_removal_past_the_schedule_passes(self):
        self.assertEqual(self.check(self.flag("0.40.0 → remove 0.42.0"), self.HEAD), [])

    def test_too_early_removal_is_refused(self):
        out = self.check(self.flag("0.46.0 → remove 0.49.0"), self.HEAD, release_as="0.48.0")
        self.assertEqual(len(out), 1)
        self.assertEqual(out[0][0], "get widgets --old")
        self.assertIn("removed in 0.48.0", out[0][1])
        self.assertIn("schedules the removal for 0.49.0", out[0][1])

    def test_a_deprecation_that_has_not_shipped_is_refused(self):
        # Deprecated on main for the next release, then removed before that
        # release ever went out: nobody was warned.
        out = self.check(self.flag("0.48.0 → remove 0.48.0"), self.HEAD)
        self.assertEqual(len(out), 1)
        self.assertIn("has not shipped yet", out[0][1])

    def test_the_release_pr_ships_in_its_own_version(self):
        # On release-please's PR the head names the release being cut.
        base = self.flag("0.45.0 → remove 0.49.0")
        self.assertEqual(self.check(base, self.HEAD, "0.48.0", "0.49.0"), [])
        self.assertEqual(len(self.check(base, self.HEAD, "0.48.0", "0.48.1")), 1)

    def test_an_unreadable_schedule_is_refused(self):
        out = self.check(["get widgets                   stable",
                          "  --old                       stable  deprecated"], self.HEAD)
        self.assertEqual(len(out), 1)
        self.assertIn("no readable schedule", out[0][1])

    def test_a_deprecated_commands_flags_follow_its_schedule(self):
        base = ["get gadgets                   stable",
                "get widgets                   stable  deprecated 0.46.0 → remove 0.49.0",
                "  --limit                     stable"]
        head = ["get gadgets                   stable"]
        keys = [k for k, _ in self.check(base, head, "0.48.0", "0.48.0")]
        self.assertEqual(keys, ["get widgets", "get widgets --limit"])
        self.assertIn("via get widgets",
                      dict(self.check(base, head, "0.48.0", "0.48.0"))["get widgets --limit"])

    def test_entries_that_stay_or_were_never_deprecated_are_not_its_business(self):
        base = ["get widgets                   stable",
                "  --keep                      stable  deprecated 0.46.0 → remove 0.49.0",
                "  --gone                      stable"]
        head = ["get widgets                   stable",
                "  --keep                      stable  deprecated 0.46.0 → remove 0.49.0"]
        self.assertEqual(self.check(base, head), [])


class ReplacedByGlobalTest(unittest.TestCase):
    GLOBAL = [
        "(global)                      stable",
        "  --context                   stable",
    ]

    def run_check(self, command, head_global):
        base = [
            "(global)                      stable",
            command + "                   stable",
            "  --context                   stable",
        ]
        head = head_global + [command + "                   stable"]
        return cc.withdrawal_findings(
            cc.surface(manifest(*base)), cc.surface(manifest(*head)))

    def test_allowlisted_key_replaced_by_a_stable_global_passes(self):
        removed, replaced, demoted = self.run_check("auth login", self.GLOBAL)
        self.assertEqual((removed, demoted), ([], []))
        self.assertEqual(replaced, ["auth login --context"])

    def test_same_name_stable_global_does_not_exempt_other_removals(self):
        removed, replaced, _ = self.run_check("get widgets", self.GLOBAL)
        self.assertEqual(removed, ["get widgets --context"])
        self.assertEqual(replaced, [])

    def test_allowlisted_key_without_a_stable_global_is_refused(self):
        for head_global in (
            ["(global)                      stable"],
            ["(global)                      stable",
             "  --context                   experimental  since 0.40.0"],
        ):
            removed, replaced, _ = self.run_check("config init", head_global)
            self.assertEqual(removed, ["config init --context"])
            self.assertEqual(replaced, [])


class UndeclaredTest(unittest.TestCase):
    # The base as main has it before the tag existed: no line says (declared).
    BASE = [
        "(global)                      stable",
        "  --agent                     stable",
        "get widgets                   stable",
        "  --limit                     stable",
        "  --spill                     experimental  since 0.40.0",
        "ingest                        experimental  since 0.39.0",
        "  --wait                      experimental  since 0.39.0",
    ]

    def check(self, head):
        return cc.undeclared_findings(cc.surface(manifest(*self.BASE)),
                                      cc.surface(manifest(*head)))

    def test_regenerating_an_old_manifest_in_the_new_format_passes(self):
        # The PR that introduces the tag: same surface, the head now tags the
        # flags that declared a tier. Nothing is new, so nothing is refused.
        head = [
            "(global)                      stable",
            "  --agent                     stable",
            "get widgets                   stable",
            "  --limit                     stable",
            "  --spill                     experimental  since 0.40.0  (declared)",
            "ingest                        experimental  since 0.39.0",
            "  --wait                      experimental  since 0.39.0  (declared)",
        ]
        self.assertEqual(self.check(head), [])

    def test_existing_inherited_stable_flags_are_left_alone(self):
        self.assertEqual(self.check(self.BASE), [])

    def test_new_inherited_stable_flag_on_a_stable_command_is_refused(self):
        head = self.BASE[:4] + ["  --sort                      stable"] + self.BASE[4:]
        self.assertEqual(self.check(head), ["get widgets --sort"])

    def test_new_declared_stable_flag_passes(self):
        head = self.BASE[:4] + ["  --sort                      stable  (declared)"] + self.BASE[4:]
        self.assertEqual(self.check(head), [])

    def test_new_experimental_flag_passes(self):
        head = self.BASE[:4] + [
            "  --sort                      experimental  since 0.40.1  (declared)",
        ] + self.BASE[4:]
        self.assertEqual(self.check(head), [])

    def test_new_global_flag_must_be_declared(self):
        head = self.BASE[:2] + ["  --trace                     stable"] + self.BASE[2:]
        self.assertEqual(self.check(head), ["(global) --trace"])
        head = self.BASE[:2] + ["  --trace                     stable  (declared)"] + self.BASE[2:]
        self.assertEqual(self.check(head), [])

    def test_flag_promoted_by_dropping_its_mark_is_refused(self):
        # Deleting MarkFlag(..., Experimental, ...) makes the flag inherit
        # stable: as much a promise nobody wrote down as a brand-new flag.
        head = self.BASE[:4] + ["  --spill                     stable"] + self.BASE[5:]
        self.assertEqual(self.check(head), ["get widgets --spill"])
        head = self.BASE[:4] + ["  --spill                     stable  (declared)"] + self.BASE[5:]
        self.assertEqual(self.check(head), [])

    def test_flags_of_a_new_stable_command_are_covered_by_its_declaration(self):
        head = self.BASE + [
            "get gadgets                   stable",
            "  --limit                     stable",
        ]
        self.assertEqual(self.check(head), [])

    def test_flags_of_a_newly_promoted_command_are_covered_by_its_declaration(self):
        head = self.BASE[:5] + [
            "ingest                        stable",
            "  --wait                      stable",
            "  --batch                     stable",
        ]
        self.assertEqual(self.check(head), [])

    def test_new_flag_on_an_experimental_command_passes(self):
        head = self.BASE + ["  --batch                     experimental"]
        self.assertEqual(self.check(head), [])


class SinceTest(unittest.TestCase):
    RELEASED = [
        "exec widget                   experimental  since 0.39.0",
        "  --wait                      experimental  since 0.40.0",
    ]

    def test_released_since_versions_survive_the_next_release(self):
        # The break this exists to fix: after 0.40.0 ships, declarations that
        # shipped in 0.39.0 and 0.40.0 are true and must stay green.
        self.assertEqual(findings(self.RELEASED, self.RELEASED, "0.40.0", "0.40.0"), [])

    def test_new_declaration_names_the_next_release(self):
        for since in ("0.40.1", "0.41.0"):
            head = self.RELEASED + ["get gadgets                   experimental  since " + since]
            self.assertEqual(findings(self.RELEASED, head, "0.40.0", "0.40.0"), [], since)

    def test_new_declaration_naming_a_shipped_release_is_refused(self):
        # 0.40.0 is internal/version on main, i.e. it already shipped without it.
        for since in ("0.39.0", "0.40.0"):
            head = self.RELEASED + ["get gadgets                   experimental  since " + since]
            out = findings(self.RELEASED, head, "0.40.0", "0.40.0")
            self.assertEqual([k for k, _ in out], ["get gadgets"], since)
            self.assertIn("already shipped", out[0][1])
            self.assertIn("expected one of 0.40.1, 0.41.0", out[0][1])

    def test_demotion_of_existing_entry_naming_a_shipped_release_is_refused(self):
        base = self.RELEASED + ["get gadgets                   stable"]
        head = self.RELEASED + ["get gadgets                   experimental  since 0.38.0"]
        self.assertEqual([k for k, _ in findings(base, head, "0.40.0", "0.40.0")], ["get gadgets"])

    def test_rewriting_a_released_since_version_is_refused(self):
        head = [
            "exec widget                   experimental  since 0.38.0",
            "  --wait                      experimental  since 0.40.0",
        ]
        out = findings(self.RELEASED, head, "0.40.0", "0.40.0")
        self.assertEqual([k for k, _ in out], ["exec widget"])
        self.assertIn("rewritten", out[0][1])

    def test_rewriting_a_released_since_version_forward_is_refused(self):
        # On the release PR 0.41.0 is an allowed value, but 0.40.0 shipped.
        head = [
            "exec widget                   experimental  since 0.39.0",
            "  --wait                      experimental  since 0.41.0",
        ]
        out = findings(self.RELEASED, head, "0.40.0", "0.41.0")
        self.assertEqual([k for k, _ in out], ["exec widget --wait"])
        self.assertIn("rewritten to 0.41.0", out[0][1])

    def test_removing_a_released_since_version_is_refused(self):
        head = [
            "exec widget                   experimental",
            "  --wait                      experimental  since 0.40.0",
        ]
        out = findings(self.RELEASED, head, "0.40.0", "0.40.0")
        self.assertEqual([k for k, _ in out], ["exec widget"])
        self.assertIn("removed", out[0][1])

    def test_promotion_drops_the_since_version(self):
        head = [
            "exec widget                   stable",
            "  --wait                      stable",
        ]
        self.assertEqual(findings(self.RELEASED, head, "0.40.0", "0.40.0"), [])

    def test_unreleased_since_version_may_be_corrected(self):
        base = self.RELEASED + ["get gadgets                   experimental  since 0.40.1"]
        head = self.RELEASED + ["get gadgets                   experimental  since 0.41.0"]
        self.assertEqual(findings(base, head, "0.40.0", "0.40.0"), [])

    def test_since_beyond_the_next_release_is_refused(self):
        for since in ("0.40.2", "0.42.0", "1.0.0"):
            head = self.RELEASED + ["get gadgets                   experimental  since " + since]
            out = findings(self.RELEASED, head, "0.40.0", "0.40.0")
            self.assertEqual([k for k, _ in out], ["get gadgets"], since)

    def test_release_pr_numbered_differently_is_refused(self):
        # Declared on main for the next patch; release-please then cuts a minor.
        main = self.RELEASED + ["get gadgets                   experimental  since 0.40.1"]
        out = findings(main, main, "0.40.0", "0.41.0")
        self.assertEqual([k for k, _ in out], ["get gadgets"])

    def test_release_pr_numbered_as_declared_passes(self):
        main = self.RELEASED + ["get gadgets                   experimental  since 0.41.0"]
        self.assertEqual(findings(main, main, "0.40.0", "0.41.0"), [])

    def test_a_pinned_release_as_is_the_only_upcoming_release(self):
        # The 0.x -> 1.0.0 transition: release-as 1.0.0 on main.
        head = self.RELEASED + ["get gadgets                   experimental  since 1.0.0"]
        self.assertEqual(findings(self.RELEASED, head, "0.40.0", "0.40.0", "1.0.0"), [])
        head = self.RELEASED + ["get gadgets                   experimental  since 0.41.0"]
        out = findings(self.RELEASED, head, "0.40.0", "0.40.0", "1.0.0")
        self.assertEqual([k for k, _ in out], ["get gadgets"])
        self.assertIn("expected one of 1.0.0", out[0][1])

    def test_not_a_version(self):
        head = self.RELEASED + ["get gadgets                   experimental  since soon"]
        self.assertEqual([k for k, _ in findings(self.RELEASED, head, "0.40.0", "0.40.0")],
                         ["get gadgets"])


class DeprecationSinceTest(unittest.TestCase):
    """A deprecation new against the base must open its window now."""

    BASE = ["get widgets                   stable",
            "  --old                       stable"]

    @staticmethod
    def deprecated(schedule):
        return ["get widgets                   stable",
                "  --old                       stable  deprecated %s, use `--new`" % schedule]

    def test_new_deprecation_naming_the_upcoming_release_passes(self):
        for since, remove in (("0.48.1", "0.50.0"), ("0.49.0", "0.51.0")):
            head = self.deprecated("%s → remove %s" % (since, remove))
            self.assertEqual(findings(self.BASE, head, "0.48.0", "0.48.0"), [], since)

    def test_backdated_new_deprecation_is_refused(self):
        # 0.47.0 and 0.48.0 shipped without the deprecation: claiming either
        # would let the flag go a release or two early.
        for since in ("0.47.0", "0.48.0"):
            head = self.deprecated("%s → remove 0.50.0" % since)
            out = findings(self.BASE, head, "0.48.0", "0.48.0")
            self.assertEqual([k for k, _ in out], ["get widgets --old"], since)
            self.assertIn("deprecated %s is new here" % since, out[0][1])

    def test_new_deprecation_beyond_the_upcoming_release_is_refused(self):
        head = self.deprecated("0.50.0 → remove 0.52.0")
        out = findings(self.BASE, head, "0.48.0", "0.48.0")
        self.assertIn("not the upcoming release", out[0][1])

    def test_new_deprecation_must_match_a_pinned_release(self):
        self.assertEqual(findings(self.BASE, self.deprecated("1.0.0 → remove 1.2.0"),
                                  "0.48.0", "0.48.0", "1.0.0"), [])
        out = findings(self.BASE, self.deprecated("0.49.0 → remove 1.2.0"),
                       "0.48.0", "0.48.0", "1.0.0")
        self.assertEqual([k for k, _ in out], ["get widgets --old"])

    def test_a_shipped_deprecation_stays_valid(self):
        base = self.deprecated("0.46.0 → remove 0.48.0")
        self.assertEqual(findings(base, base, "0.48.0", "0.48.0"), [])

    def test_backdating_an_existing_deprecation_is_refused(self):
        base = self.deprecated("0.49.0 → remove 0.51.0")
        head = self.deprecated("0.47.0 → remove 0.49.0")
        self.assertEqual([k for k, _ in findings(base, head, "0.48.0", "0.48.0")],
                         ["get widgets --old"])

    def test_a_deprecated_command_is_checked_too(self):
        base = ["get widgets                   stable"]
        head = ["get widgets                   stable  deprecated 0.48.0 → remove 0.50.0"]
        self.assertEqual([k for k, _ in findings(base, head, "0.48.0", "0.48.0")],
                         ["get widgets"])


class NextReleasesTest(unittest.TestCase):
    def test_ordinary_pr_is_the_next_patch_or_minor(self):
        self.assertEqual(releases("0.48.0", "0.48.0"), [(0, 48, 1), (0, 49, 0)])
        self.assertEqual(releases("1.2.3", "1.2.3"), [(1, 2, 4), (1, 3, 0)])

    def test_release_pr_is_its_own_version(self):
        self.assertEqual(releases("0.48.0", "1.0.0", "1.0.0"), [(1, 0, 0)])
        self.assertEqual(releases("1.2.3", "2.0.0"), [(2, 0, 0)])

    def test_release_as_pins_it(self):
        self.assertEqual(releases("0.48.0", "0.48.0", "1.0.0"), [(1, 0, 0)])

    def test_release_as_at_or_below_the_base_is_stale(self):
        self.assertEqual(releases("1.0.0", "1.0.0", "1.0.0"), [(1, 0, 1), (1, 1, 0)])

    def test_a_pending_minor_bump_leaves_only_the_next_minor(self):
        self.assertEqual(releases("0.49.0", "0.49.0", minor_at_least=True), [(0, 50, 0)])
        self.assertEqual(releases("1.2.3", "1.2.3", minor_at_least=True), [(1, 3, 0)])

    def test_a_release_pr_or_a_pin_still_decides(self):
        self.assertEqual(releases("0.49.0", "0.50.0", minor_at_least=True), [(0, 50, 0)])
        self.assertEqual(releases("0.49.0", "0.49.0", "1.0.0", True), [(1, 0, 0)])

    def test_reads_release_as_from_the_config(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "release-please-config.json")
            for config, want in (
                ({"packages": {".": {"release-as": "1.0.0"}}}, (1, 0, 0)),
                ({"release-as": "1.0.0", "packages": {".": {}}}, (1, 0, 0)),
                ({"bump-minor-pre-major": True, "packages": {".": {}}}, None),
            ):
                with open(path, "w", encoding="utf-8") as fh:
                    json.dump(config, fh)
                self.assertEqual(cc.release_as_of(path), want, config)
            self.assertIsNone(cc.release_as_of(os.path.join(d, "missing.json")))


class MinorBumpPendingTest(unittest.TestCase):
    """Which commits on the base make the next release at least a minor,
    matching release-please's DefaultVersioningStrategy."""

    CONFIG = {"bump-minor-pre-major": True}

    def pending(self, messages, version="0.49.0", config=None):
        return cc.minor_bump_pending(messages, cc.parse_version(version),
                                     self.CONFIG if config is None else config)

    def test_fixes_and_chores_leave_a_patch_possible(self):
        self.assertIsNone(self.pending([
            "fix(query): apply a window (#917)",
            "chore(deps): bump golang.org/x/net",
            "docs(stability): regenerate manifest",
            "Merge branch 'main' into feature",
        ]))
        self.assertIsNone(self.pending([]))

    def test_a_feat_bumps_the_minor(self):
        msg = "feat(get): page lists with --page-key"
        self.assertEqual(self.pending(["fix: a", msg, "feat: b"]), msg)
        self.assertEqual(self.pending(["feat: b"], "1.2.3"), "feat: b")

    def test_a_feat_is_a_patch_under_bump_patch_for_minor_pre_major(self):
        config = {"bump-minor-pre-major": True, "bump-patch-for-minor-pre-major": True}
        self.assertIsNone(self.pending(["feat: b"], config=config))
        self.assertEqual(self.pending(["feat: b"], "1.0.0", config), "feat: b")

    def test_a_breaking_change_bumps_the_minor_before_1_0(self):
        for msg in ("fix(cloud)!: remove --name",
                    "feat!: one identifier rule",
                    "refactor: x\n\nBREAKING CHANGE: y",
                    "fix: x\n\nBREAKING-CHANGE: y"):
            self.assertEqual(self.pending([msg]), msg)

    def test_a_breaking_change_is_not_guessed_as_a_minor_otherwise(self):
        # From 1.0 on, or pre-1.0 without bump-minor-pre-major, it is a major.
        self.assertIsNone(self.pending(["fix!: x"], "1.2.3"))
        self.assertIsNone(self.pending(["feat!: x"], "1.2.3"))
        self.assertIsNone(self.pending(["fix!: x"], config={}))

    def test_reads_the_root_package_options(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "release-please-config.json")
            with open(path, "w", encoding="utf-8") as fh:
                json.dump({"bump-minor-pre-major": True,
                           "packages": {".": {"bump-patch-for-minor-pre-major": True}}}, fh)
            self.assertEqual(cc.release_please_options(path),
                             {"bump-minor-pre-major": True, "bump-patch-for-minor-pre-major": True})
            self.assertEqual(cc.release_please_options(os.path.join(d, "missing.json")), {})


class CommitsSinceReleaseTest(unittest.TestCase):
    """The base's commits after the last change to the Version line."""

    def git(self, *args):
        subprocess.run(["git", *args], cwd=self.dir, check=True, capture_output=True,
                       env={**os.environ, "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid",
                            "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid"})

    def commit(self, message, version=None, other=None):
        if version is not None:
            path = os.path.join(self.dir, cc.VERSION_FILE)
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "w", encoding="utf-8") as fh:
                fh.write('package version\n\nvar Version = "%s"\n' % version)
        if other is not None:
            with open(os.path.join(self.dir, "other.txt"), "w", encoding="utf-8") as fh:
                fh.write(other)
        self.git("add", "-A")
        self.git("commit", "-q", "--allow-empty", "-m", message)

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.dir = self._tmp.name
        self.git("init", "-q", "-b", "main")
        self._cwd = os.getcwd()
        os.chdir(self.dir)

    def tearDown(self):
        os.chdir(self._cwd)
        self._tmp.cleanup()

    def test_lists_the_commits_after_the_release(self):
        self.commit("feat: before the release", version="0.48.0")
        self.commit("chore(main): release 0.49.0", version="0.49.0")
        self.commit("fix: one\n\nbody", other="1")
        self.commit("feat: two", other="2")
        self.assertEqual(cc.commits_since_release("main"), ["feat: two", "fix: one\n\nbody"])

    def test_moving_the_version_file_is_not_a_release(self):
        legacy = os.path.join(self.dir, cc.LEGACY_VERSION_FILE)
        os.makedirs(os.path.dirname(legacy))
        with open(legacy, "w", encoding="utf-8") as fh:
            fh.write('package version\n\nvar Version = "0.49.0"\n')
        self.git("add", "-A")
        self.git("commit", "-q", "-m", "chore(main): release 0.49.0")
        self.commit("feat: before the move", other="1")
        os.makedirs(os.path.dirname(os.path.join(self.dir, cc.VERSION_FILE)))
        self.git("mv", cc.LEGACY_VERSION_FILE, cc.VERSION_FILE)
        self.git("commit", "-q", "-m", "refactor!: move to internal")
        self.assertEqual(cc.commits_since_release("main"),
                         ["refactor!: move to internal", "feat: before the move"])

    def test_nothing_since_the_release(self):
        self.commit("chore(main): release 0.49.0", version="0.49.0")
        self.assertEqual(cc.commits_since_release("main"), [])

    def test_an_unknown_ref_lists_nothing(self):
        self.commit("chore(main): release 0.49.0", version="0.49.0")
        self.assertEqual(cc.commits_since_release("no-such-ref"), [])


class ParseVersionTest(unittest.TestCase):
    def test_accepts_prefix_and_prerelease(self):
        self.assertEqual(cc.parse_version("v0.39.0-rc.1"), (0, 39, 0))

    def test_rejects_non_versions(self):
        for s in ("0.39", "x.y.z", ""):
            with self.assertRaises(ValueError):
                cc.parse_version(s)


if __name__ == "__main__":
    unittest.main()
