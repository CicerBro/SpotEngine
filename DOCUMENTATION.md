# SpotEngine administration

For installation and the first scan, see the [README](README.md#install-with-docker-compose).

- [Legacy signatures and moderation](#legacy-signatures-and-moderation)
  - [Moderation decisions](#moderation-decisions)
  - [Five-day limit](#five-day-limit)
  - [Recheck late global commands](#recheck-late-global-commands)
  - [Replay moderation](#replay-moderation)

## Legacy signatures and moderation

SpotEngine uses [Spotweb's public keys](https://github.com/spotweb/spotweb/blob/a0613bc7562fa9154d3993f3edbeea838b2bfb69/lib/services/Upgrade/Services_Upgrade_Settings.php#L189-L201) in their original roles. Keys 3 and 4 check legacy spot headers. Only key 2 (Team ONG) has global removal authority by default. A personal `DISPOSE` must pass signature and proof-of-work checks and match the verified owner of the target. SpotEngine gives these targets priority within each enrichment queue and still respects retry deadlines and limits.

Self-signed posts (key 7) require proof of work. The SHA-1 digest of the case-sensitive Message-ID including angle brackets must start with two zero bytes. A valid header signature can establish ownership for personal removals even when the XML signature fails. SpotEngine compares full public key fingerprints. A verified XML owner takes precedence, and only verified XML can grant an allowlist exception.

**Authorized removals are permanent.** Legacy signatures carry a risk of forgery. Verification uses OpenSSL 3 or 4 on Linux or Homebrew OpenSSL on macOS. The Docker image includes OpenSSL. Unsupported signatures remain untrusted.

| Setting | Default | Effect |
| --- | --- | --- |
| `SPOTNET_VERIFY_LEGACY_POSTER_SIGNATURES` | `true` | Verify 384-bit and 512-bit poster signatures for ownership, personal removals and allowlists. The old `SPOTNET_VERIFY_LEGACY_USERS` setting applies only when the new one is unset. |
| `SPOTNET_MODERATOR_KEYS` | `team-ong` | Use `none` to disable global moderation or a JSON array of trusted public keys to replace the default. An empty environment value takes the default. |

### Moderation decisions

Open **Admin → Moderation** to see verified removal commands. **Target** identifies the spot, **Command** identifies the removal request and **Signer** identifies the key that signed it. A **Global moderator** badge means SpotEngine trusts that key to remove other people's spots.

| Outcome | What happened |
| --- | --- |
| Applied | SpotEngine removed the spot from the local catalog or blocked its insertion. Future scans cannot restore it. |
| Late | A personal removal arrived through normal retrieval and its signed timestamp was more than 120 hours after the spot. Older installations may also have [global commands to recheck](#recheck-late-global-commands). |
| Unauthorized | The signature verified, but the signer lacked global authority and SpotEngine could not verify a matching owner key. The command did not remove the spot. |
| Pending | SpotEngine is waiting for the target spot or the details needed to check ownership. |
| Already removed | Another command already removed the same target. |

**Posted** is the signed time of the removal command. **Recorded** is when SpotEngine stored it. **Decided** is when SpotEngine assigned the outcome and stays blank while the command is pending.

### Five-day limit

| Signer | Normal forward retrieval | Backfill |
| --- | --- | --- |
| Trusted global moderator | No time limit | No time limit |
| Verified original poster | Up to and including 120 hours | No time limit |

SpotEngine compares **Posted** with the target spot's original posting time, which the log does not show. Import delays never count. The [Spotweb discussion of Spotnet 1.8.5.8](https://github.com/spotweb/spotweb/issues/133) describes the personal limit. [Spotweb also checks the age only for personal removals](https://github.com/spotweb/spotweb/blob/a0613bc7562fa9154d3993f3edbeea838b2bfb69/lib/services/Retriever/Services_Retriever_Spots.php#L739-L763).

SpotEngine waives the personal time limit when importing historical commands during the initial backward scan or a backfill. Signature, proof-of-work and owner checks still apply. SpotEngine remembers how it received the command, even if the target or ownership details arrive later. A backfill can reconsider a previously late personal command when it encounters the same signed command again. A moderation replay alone does not grant this exemption.

### Recheck late global commands

After upgrading and running migrations, run this once on installations that used the old global time limit.

```sh
./app spot:recheck-global-moderation
```

The command uses the global trust recorded when each command was verified. It processes only **Late** global commands in batches of up to 500 targets, without contacting Usenet or moving either checkpoint. It permanently removes matching spots and their download history. Duplicate removals count once. Missing targets stay pending unless a retained decision already blocks them. You can safely rerun the command after an interruption.

Older records lack a backfill flag. The upgrade keeps the five-day limit on those personal commands until a backfill encounters them again.

### Replay moderation

After changing trust settings, replay previously scanned articles and enrich outstanding targets.

```sh
./app spot:retrieve --replay-moderation
./app spot:enrich --moderation-only
```

Replay reads previously scanned overview ranges from newest to oldest on the configured provider and group. It preserves both checkpoints and never imports new spots. It removes matching historical key 7 posts that fail proof of work and rechecks pending or previously unauthorized personal removals against signed original headers. Applied decisions remain permanent. Rerun after interruption. Use `--limit` to restrict the replay to the newest article numbers. Targeted enrichment processes all eligible moderation targets unless you pass `--limit`. The usual retry policy applies.
