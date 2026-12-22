import 'dart:math' as math;

import 'package:audio_service/audio_service.dart';
import 'package:path/path.dart' as p;

/// A track's tags as served by the gateway's `/audio/tags` (fields absent
/// when the file has no such tag).
class AudioTags {
  const AudioTags({
    this.title,
    this.artist,
    this.album,
    this.albumArtist,
    this.genre,
    this.year,
    this.trackNumber,
    this.discNumber,
    this.hasPicture = false,
    this.bitRateKbps,
    this.replayGainDb,
  });

  final String? title;
  final String? artist;
  final String? album;
  final String? albumArtist;
  final String? genre;
  final int? year;
  final int? trackNumber;
  final int? discNumber;
  final bool hasPicture;
  final int? bitRateKbps;
  final double? replayGainDb;

  factory AudioTags.fromJson(Map<String, dynamic> json) => AudioTags(
        title: json['title'] as String?,
        artist: json['artist'] as String?,
        album: json['album'] as String?,
        albumArtist: json['albumArtist'] as String?,
        genre: json['genre'] as String?,
        year: json['year'] as int?,
        trackNumber: json['trackNumber'] as int?,
        discNumber: json['discNumber'] as int?,
        hasPicture: json['hasPicture'] as bool? ?? false,
        bitRateKbps: json['bitRateKbps'] as int?,
        replayGainDb: (json['replayGainDb'] as num?)?.toDouble(),
      );

  /// [item] with these tags; an untagged title keeps the file name.
  MediaItem applyTo(MediaItem item) => item.copyWith(
        title: title ?? item.title,
        artist: artist ?? albumArtist,
        album: album,
        genre: genre,
        extras: {
          ...?item.extras,
          taggedExtra: true,
          if (year != null) 'year': year,
          if (trackNumber != null) 'trackNumber': trackNumber,
          if (discNumber != null) 'discNumber': discNumber,
          if (bitRateKbps != null) 'bitRateKbps': bitRateKbps,
          if (replayGainDb != null) 'replayGainDb': replayGainDb,
        },
      );
}

/// Set in a [MediaItem]'s extras once tags were applied to it.
const taggedExtra = 'tagged';

/// The file path a queue entry was built from (its id is the file URL).
String? mediaItemPath(MediaItem item) => item.extras?['path'] as String?;

/// "2001 · Track 3 · Electronic" for the parts [item] has, or "".
String trackDetails(MediaItem item) => [
      if (item.extras?['year'] case final int year) '$year',
      if (item.extras?['trackNumber'] case final int track) 'Track $track',
      if (item.genre case final String genre) genre,
    ].join(' · ');

/// "FLAC · 912 kbps · RG -7.2 dB" for the parts known of [item].
String technicalDetails(MediaItem item) {
  final suffix = p.extension(mediaItemPath(item) ?? '');
  return [
    if (suffix.length > 1) suffix.substring(1).toUpperCase(),
    if (item.extras?['bitRateKbps'] case final int rate) '$rate kbps',
    if (item.extras?['replayGainDb'] case final double gain)
      'RG ${gain.toStringAsFixed(1)} dB',
  ].join(' · ');
}

/// The player volume that applies [item]'s ReplayGain; full volume without one.
// ponytail: attenuates only - players cap volume at 1.0, so a quiet track's
// positive gain is ignored (boosting would need a limiter and the peak tags).
double replayGainVolume(MediaItem item) =>
    switch (item.extras?['replayGainDb']) {
      final double gain => math.min(1.0, math.pow(10, gain / 20).toDouble()),
      _ => 1.0,
    };
