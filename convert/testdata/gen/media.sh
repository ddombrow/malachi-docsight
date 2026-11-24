#!/bin/sh
# Write small tagged media fixtures with ffmpeg: FLAC (Vorbis comments),
# M4A (iTunes ilst atoms) and an MP4 video (track size), half a second each.
set -eu
cd "$(dirname "$0")/.."
tags="-metadata title=Fixture -metadata artist=Docsight -metadata album=Tests -metadata genre=Noise -metadata date=2026 -metadata track=3/9"
ffmpeg -v error -y -f lavfi -i "sine=frequency=440:sample_rate=8000:duration=0.5" -ac 1 $tags media.flac
ffmpeg -v error -y -f lavfi -i "sine=frequency=440:sample_rate=8000:duration=0.5" -ac 1 -c:a aac -b:a 16k $tags media.m4a
ffmpeg -v error -y -f lavfi -i "color=c=blue:size=64x48:duration=0.5:rate=4" -c:v mpeg4 -metadata title="Fixture video" media.mp4
ls -la media.flac media.m4a media.mp4
