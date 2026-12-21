# Changelog

## [2.0.1](https://github.com/GlueOps/manual-approval/compare/v2.0.0...v2.0.1) (2026-12-20)


### Miscellaneous Chores

* stop forcing the release version now that v2.0.0 is out ([#133](https://github.com/GlueOps/manual-approval/issues/133)) ([b11e57e](https://github.com/GlueOps/manual-approval/commit/b11e57ec5ebdc8036b9a63ca878ca0881b3515d7))

## [2.0.0](https://github.com/GlueOps/manual-approval/compare/v1.13.1...v2.0.0) (2026-12-20)


### ⚠ BREAKING CHANGES

* An approvers entry that isn't a team the token can read must be a user who can be assigned issues in the repository the issue is opened in, or the action fails before opening the issue. A team entry used with a token that lacks organization Members: read used to be treated as a username that anyone owning that login could approve as; it is now an error. Give team gates a token with Members: read.
* timeout-minutes under with: now times out the approval: after that many minutes without a decision the action closes the issue and fails with approval-status=timed-out. Upstream ignored this input, so a workflow that still sets it will now stop waiting at that value; remove it to keep waiting with no limit. Values that aren't a whole number from 1 to 50400 fail before the issue is opened.
* The action fails before opening the issue when an approver isn't a GitHub username, app bot or team slug (for example "@alice" or "org/team"), when the approvers list has no names, when no approvers remain after initiator exclusion, or when minimum-approvals is negative. These configurations used to wait forever.
* additional-approved-words and additional-denied-words are matched as literal text, not regular expressions. Empty entries are ignored (a trailing comma used to let a bare "." approve). The action fails before opening the issue if a word is only punctuation, contains a line break, or is both an approve and a deny word, built-in words included.
* API failures during the wait now report approval-status=error and always fail the step, even with fail-on-denial: false. A cancelled run reports approval-status=cancelled. If you branch on approval-status == 'denied', check == 'approved' instead.

### Features

* add approved-by output and log who decided ([#106](https://github.com/GlueOps/manual-approval/issues/106)) ([1057bac](https://github.com/GlueOps/manual-approval/commit/1057bac5fad39ee43ccba4996c279494d9d8e58a))
* add timeout-minutes input ([b526ca9](https://github.com/GlueOps/manual-approval/commit/b526ca9b76887ad68401bbb60d5039a7a54843de))
* reject invalid approvers and minimum-approvals at startup ([b95515f](https://github.com/GlueOps/manual-approval/commit/b95515f332f25de27cf9b5371bee1892a77bd5ba))


### Bug Fixes

* count approvers case-insensitively ([#103](https://github.com/GlueOps/manual-approval/issues/103)) ([1303007](https://github.com/GlueOps/manual-approval/commit/130300744fd65dfb7d3d502f0a8582be29697084))
* match approval words literally and reject blank or conflicting words ([b11e54f](https://github.com/GlueOps/manual-approval/commit/b11e54f1c5ccee156e9f5f04777829d47d7656df))
* reject approvers that aren't a readable team or an assignable user ([ab6edd6](https://github.com/GlueOps/manual-approval/commit/ab6edd62209470e8e2d6d7d2e56e90a46456f82d))
* report API failures as error instead of denied ([811ea7a](https://github.com/GlueOps/manual-approval/commit/811ea7af3455e91722ab480ff66be1b17228e592))


### Documentation

* add a table of how the fork differs from upstream ([#117](https://github.com/GlueOps/manual-approval/issues/117)) ([48d7209](https://github.com/GlueOps/manual-approval/commit/48d72091be89f086e7cb1c53ccbd031249c123c6))
* rewrite the readme for v2 ([#108](https://github.com/GlueOps/manual-approval/issues/108)) ([371f706](https://github.com/GlueOps/manual-approval/commit/371f706fa41153a646e295bc2cc75fd7683427f9))


### Build System

* build the action from source with pinned, vendored dependencies ([#86](https://github.com/GlueOps/manual-approval/issues/86)) ([8790c0a](https://github.com/GlueOps/manual-approval/commit/8790c0a40496b279d8e6d9b8a95404f20eacdfe3))
* **deps:** upgrade to go 1.27 and go-github v93 ([#101](https://github.com/GlueOps/manual-approval/issues/101)) ([7ec59b9](https://github.com/GlueOps/manual-approval/commit/7ec59b9619914859c2df01316b44ee4d5f8c4125))


### Continuous Integration

* add end-to-end timeout and cancel tests ([#110](https://github.com/GlueOps/manual-approval/issues/110)) ([fc78b57](https://github.com/GlueOps/manual-approval/commit/fc78b57e7e5d378595aa05d4a676eca16d1c6984))
* add release-please ([#89](https://github.com/GlueOps/manual-approval/issues/89)) ([0c7cb53](https://github.com/GlueOps/manual-approval/commit/0c7cb53d21719fb4f2734e273ff7117e834ea8d5))
* keep pre-commit hooks pinned by sha and scope workflow tokens ([#124](https://github.com/GlueOps/manual-approval/issues/124)) ([1115eb7](https://github.com/GlueOps/manual-approval/commit/1115eb72f6a7e905ed6e9a46c70a507f6435cdda))
