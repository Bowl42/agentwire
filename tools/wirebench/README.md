# wirebench

The neutral log's JSON form against its protobuf wire encoding
(`spec/neutral.md` §23, package `wireproto`) on realistic logs. It is its
own module, so the protobuf, protocompile and zstd dependencies stay out of
agentwire.

```sh
go test -run 'TestRoundTrip|TestProtoDescribesTheEncoding|TestWireSizes' -v   # lossless; the .proto matches; sizes
go test -run '^$' -bench . -benchtime 2s -timeout 60m                          # encode, decode, fold
```

## What it compares

- **JSON:** the log as stored, one entry per line, encoded and decoded as the
  codecs do (`internal/native`: sorted keys, numbers as `json.Number`).
- **protobuf:** `wireproto`, the official encoding: every member name the
  schemas declare is a field number pinned in `schema/agentwire.fields`
  (the most frequent names on one-byte tags), values are typed (zigzag
  varints for integers that fit int64, length-delimited strings, number
  text for other numbers, nested messages), other members are written with
  their name. Messages are length-delimited.

`TestProtoDescribesTheEncoding` compiles `schema/agentwire.proto` with
protocompile and checks every message of every dataset with protobuf's own
runtime: it parses with no field the .proto lacks and marshals back,
deterministically, to the same bytes.

## Datasets

- `claude-code`, `codex`, `pi`, `acp`: the four captured fixtures
  (`conformance/codecs/*`), decoded by their codecs and repeated to about
  8 MB of JSON, every id rewritten per copy so the fold sees new entities.
- `large-text`: 20 turns, each answered with one 256 KiB message.
- `small-chunks`: one answer streamed as 200,000 deltas of 8 bytes.

Throughput (MB/s) is always measured against the JSON size of the same
entries, so the two forms compare directly.

## Results (2026-11-27, Apple M5 Max, Go 1.27, `-benchtime 2s`)

Sizes on the wire (bytes):

| dataset | entries | JSON | protobuf | protobuf / JSON | JSON gzip | protobuf gzip | JSON zstd | protobuf zstd |
|---|---|---|---|---|---|---|---|---|
| claude-code | 26,312 | 8,518,001 | 6,261,384 | 0.74 | 484,763 | 392,514 | 449,278 | 400,496 |
| codex | 20,496 | 8,611,596 | 6,740,433 | 0.78 | 340,048 | 251,886 | 305,488 | 238,307 |
| pi | 22,797 | 8,512,272 | 5,982,871 | 0.70 | 565,804 | 458,798 | 505,377 | 425,489 |
| acp | 13,064 | 8,468,759 | 6,794,782 | 0.80 | 272,343 | 186,600 | 181,890 | 143,564 |
| large-text | 120 | 5,263,618 | 5,256,280 | 1.00 | 1,093,725 | 1,095,194 | 1,138,593 | 1,137,797 |
| small-chunks | 200,006 | 25,689,891 | 14,089,420 | 0.55 | 1,499,494 | 1,381,935 | 1,191,315 | 1,163,211 |

Encode and decode, MB/s of JSON-equivalent content (allocations per op):

| dataset | encode JSON | encode protobuf | decode JSON | decode protobuf |
|---|---|---|---|---|
| claude-code | 313 (332k) | 419 (124k) | 123 (1.57M) | 317 (788k) |
| codex | 312 (302k) | 343 (110k) | 127 (1.50M) | 339 (778k) |
| pi | 300 (312k) | 382 (114k) | 126 (1.48M) | 336 (770k) |
| acp | 352 (171k) | 430 (74k) | 129 (1.41M) | 368 (786k) |
| large-text | 2,419 (1.2k) | 6,156 (0.5k) | 966 (5.0k) | 16,362 (2.3k) |
| small-chunks | 196 (2.40M) | 343 (0.80M) | 94 (7.01M) | 198 (3.20M) |

Fold end to end, MB/s (wire form to state and projection). The reducer reads
JSON, so the protobuf path converts each message to its JSON line first
(`wireproto.ToJSON`), as a reader of the protobuf wire does; that
conversion is what it costs over folding JSON directly.

| dataset | JSON | protobuf |
|---|---|---|
| claude-code | 47.1 | 36.4 |
| codex | 50.4 | 38.9 |
| pi | 39.4 | 32.4 |
| acp | 86.3 | 58.6 |
| large-text | 296.6 | 249.5 |
| small-chunks | 46.8 | 31.2 |

The reducer has its own regression benchmark, `go test ./fold -bench
BenchmarkFold`.
