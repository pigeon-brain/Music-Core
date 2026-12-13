# Historical benchmarks

[한국어](benchmarks.ko.md) · [Music Core](../README.md)

These results come from the October 2026 development records. The player and server versions below predate 0.7.8. The Go image test compares two implementations in a development build.

## Windows playback · October 4

Each player played the same generated three-minute stereo FLAC at 96 kHz / 24 bit, with a 960 px cover, one track in the queue and a 1240 × 822 window. After at least 30 seconds of warm-up, each configuration ran once for 40 samples at one-second intervals. The audio engine is included. Feishin used Web Audio with a separate server excluded from the measurement.

| Player | Median USS (MiB) | Median RSS (MiB) | Mean CPU |
| --- | ---: | ---: | ---: |
| Music Core 0.3.92 · local file | 109.38 | 601.54 | 3.13% |
| Music Core 0.3.92 · including local Core | 185.83 | 703.39 | 3.69% |
| Feishin 1.17.0 | 317.27 | 845.08 | 5.20% |

USS counts memory unique to the measured processes. RSS includes shared pages and can count them repeatedly when added across processes. CPU usage is relative to one core.

## Server requests · Core 0.3.91 and Navidrome 0.63.2

Each cell shows the median and 95th percentile in milliseconds after HTTP warm-up. The two servers had different execution environments, network paths and response sizes. Use these observations to understand the workloads. They cannot establish a general ranking or predict current Go server performance.

| Request | Core | Navidrome |
| --- | ---: | ---: |
| 50 albums, 30 requests | 17.97 / 20.69 | 5.97 / 8.00 |
| 36 covers at 384 px, concurrency 4, 12 batches | 87.85 / 108.29 | 37.96 / 42.36 |
| 256 KiB ranges from four FLAC files, 32 requests | 6.45 / 38.25 | 4.73 / 14.81 |

## Go thumbnail generation · October 6

The same Go HTTP server processed a 1024 × 512 PNG at 384 px. Each implementation ran 40 times in alternating ABBA order. Disk caching was disabled. Cold cases cleared the memory cache before each request. Times are median / p95 in milliseconds.

| Request | Command per image | Reused native worker |
| --- | ---: | ---: |
| Local thumbnail, cold | 58.951 / 68.262 | 8.635 / 9.066 |
| Remote thumbnail, cold | 62.581 / 71.496 | 8.510 / 9.138 |
| Local thumbnail, memory hit | 0.902 / 1.136 | 0.769 / 0.897 |
| Authorized HTTP 304 | 0.827 / 1.147 | 0.883 / 1.161 |

Reusing the worker reduced cold thumbnail latency. The HTTP 304 median rose slightly. These timings cover image requests only.
