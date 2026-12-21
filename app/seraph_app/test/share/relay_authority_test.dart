import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

/// There is no Android unit-test setup, so the relay's content authority is
/// checked from the sources: a mismatch (once `..relay`) breaks Open with.
void main() {
  const kotlin = 'android/app/src/main/kotlin/net/umbasa/seraph/app';
  final provider = File('$kotlin/RelayProvider.kt').readAsStringSync();
  final activity = File('$kotlin/MainActivity.kt').readAsStringSync();
  final manifest =
      File('android/app/src/main/AndroidManifest.xml').readAsStringSync();

  test('one authority function builds "<package>.relay"', () {
    expect(provider, contains(r'fun authority(packageName: String?) = "$packageName.relay"'));
    expect(manifest, contains(r'android:authorities="${applicationId}.relay"'));
  });

  test('both the provider and the activity use it', () {
    expect(provider, contains('authority = authority(context?.packageName)'));
    expect(activity,
        contains(r'content://${RelayProvider.authority(packageName)}/'));
    expect(activity, isNot(contains('AUTHORITY_SUFFIX')));
  });
}
