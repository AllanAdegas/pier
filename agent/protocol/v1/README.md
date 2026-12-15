English | [Português](README.pt-BR.md)

# Pier host metrics v1

This experimental reader is disabled by default. Pier does not install or start an agent. The local server always uses the built-in collector. Docker inventory and container metrics still come from Go.

## Pilot configuration

Set the following variables on the panel and restart it. With Compose, recreate the panel container for environment changes to take effect. Replace the examples with server IDs from Pier.

```dotenv
PIER_METRICS_AGENT=1
PIER_METRICS_AGENT_SERVERS=serverid1=shadow,serverid2=prefer
```

- `off` and unlisted IDs keep the existing collector. Setting `PIER_METRICS_AGENT=0` overrides the whole list, even when it is invalid.
- `shadow` keeps the built-in readings. It logs absolute CPU, memory and disk differences for comparable readings within five seconds of each other. It writes no extra history or alerts.
- `prefer` uses valid sections and falls back to the built-in collector for missing ones. A bad snapshot falls back for both sections. A Docker failure still fails the collection.

One shared collection serves the API, alerts and history. The pilot adds at most one file read with a one-second deadline within the existing 30-second budget. A failed SSH connection affects both sources. The normal five-second cache still applies.

## File contract

Publish a single UTF-8 JSON object by atomic rename at `/run/pier-agent/metrics-v1.json`. Keep it in a protected directory readable by the SSH user. Use a regular file of at most 1 MiB. Pier reads it over the existing SSH connection. The file cannot specify commands, credentials, paths to open or server IDs.

See [the schema](metrics.schema.json) and the [complete](examples/complete.json), [partial](examples/partial.json) and [invalid](examples/invalid.json) fixtures. Their timestamps are fixed for testing. The sample directory is `/data/pier`.

- Set `version` to 1. Unknown fields are ignored. Use a fresh random 16-byte `boot_id` in lowercase hexadecimal on each agent start. Increment `sequence` from 1 for each published snapshot. The reader validates these fields without retaining them across reads.
- Use a common UTC `collected_at` in RFC 3339 with a trailing Z and an actual measurement interval in seconds in (0, 15]. At read time the snapshot may be at most 15 seconds old or two seconds ahead of the panel. Combined readings preserve the earlier timestamp.
- Omit unsupported capabilities. Each supported section contains either `data` or `"error": "unavailable"`. Preserve measured zeroes. Missing or invalid required counters invalidate the snapshot.
- Host CPU is a percentage from 0 to 100. Report uptime in seconds, load averages over 1, 5 and 15 minutes, and memory and swap in bytes. Used RAM is total minus Linux MemAvailable. Available memory and used swap must fit their respective totals.
- Disk counters are bytes for the filesystem containing the configured data directory. Available space excludes reserved blocks. Used plus available cannot exceed total. Set `data_dir_sha256` to the lowercase SHA-256 hex digest of the exact UTF-8 directory string, without a trailing newline. A mismatch selects the built-in disk collector.
