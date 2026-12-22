import 'package:audio_service/audio_service.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/media_player/audio_tags.dart';

void main() {
  const item = MediaItem(id: 'u', title: 't', extras: {'path': 'a/b.flac'});

  MediaItem tagged(Map<String, dynamic> json) =>
      AudioTags.fromJson(json).applyTo(item);

  test('ReplayGain lowers the volume and never raises it', () {
    expect(replayGainVolume(tagged({'replayGainDb': -20})), closeTo(0.1, 1e-9));
    expect(replayGainVolume(tagged({'replayGainDb': 3.5})), 1.0);
    expect(replayGainVolume(tagged({})), 1.0);
  });

  test('the technical line shows only what is known', () {
    expect(
        technicalDetails(tagged({'bitRateKbps': 912, 'replayGainDb': -7.23})),
        'FLAC · 912 kbps · RG -7.2 dB');
    expect(technicalDetails(item), 'FLAC');
  });
}
