import 'dart:async';

import 'package:dio/dio.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:seraph_app/src/gallery/gallery_grid_controller.dart';
import 'package:seraph_app/src/gallery/gallery_models.dart';
import 'package:seraph_app/src/gallery/gallery_search_controller.dart';
import 'package:seraph_app/src/gallery/gallery_service.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_erase_service.dart';
import 'package:seraph_app/src/gallery/mirror/gallery_mirror.dart';

import 'gallery_test_support.dart';

/// A service whose `search` answers through [answer], which may be slow
/// (returns a Future) or throw.
GalleryService _service(
  Future<List<String>> Function(Map<String, dynamic> query) answer,
) {
  final dio = Dio();
  dio.interceptors.add(
    InterceptorsWrapper(
      onRequest: (options, handler) async {
        try {
          final paths = await answer(options.queryParameters);
          handler.resolve(
            Response(
              requestOptions: options,
              statusCode: 200,
              data: {
                'items': [
                  for (final p in paths)
                    {'providerId': 'space-a', 'path': p, 'score': 1},
                ],
              },
            ),
          );
        } catch (_) {
          handler.reject(
            DioException(
              requestOptions: options,
              response: Response(requestOptions: options, statusCode: 500),
              type: DioExceptionType.badResponse,
            ),
          );
        }
      },
    ),
  );
  return GalleryService(
    FakeSettingsController(),
    FakeLoginController(),
    dio: dio,
  );
}

/// A service whose every request is answered by [answer], so a test can read
/// back the request that actually went out - what a wire-contract test needs,
/// where [ _service]'s "here are the hit paths" is not enough.
GalleryService _rawService(
  Response<dynamic> Function(RequestOptions options) answer, {
  Duration parseQueryTimeout = GalleryService.defaultParseQueryTimeout,
}) {
  final dio = Dio();
  dio.interceptors.add(InterceptorsWrapper(onRequest: (options, handler) {
    final response = answer(options);
    if ((response.statusCode ?? 200) >= 400) {
      handler.reject(DioException(
        requestOptions: options,
        response: response,
        type: DioExceptionType.badResponse,
      ));
    } else {
      handler.resolve(response);
    }
  }));
  return GalleryService(
    FakeSettingsController(),
    FakeLoginController(),
    dio: dio,
    parseQueryTimeout: parseQueryTimeout,
  );
}

String _p(int i) => '/Photos/photo-$i.jpg';
(String, String) _k(int i) => ('space-a', _p(i));

void main() {
  late GalleryMirror mirror;

  setUp(() async {
    final db = openTestMirrorDatabase();
    addTearDown(db.close);
    mirror = GalleryMirror(db);
    await populateMirror(db, count: 5); // photo-0 newest, 1 day apart
  });

  Future<List<String>> paths(GalleryFilter f) async => [
        for (final i in await mirror.queryItems(filter: f)) i.path!,
      ];

  test('text search is membership in Capture Date order, intersected with '
      'other filters', () async {
    final ai = GalleryAiFilter(
      text: 'sunrise',
      keys: [_k(3), _k(0), _k(2), _k(4)],
    );
    expect(await paths(GalleryFilter(ai: ai)), [_p(0), _p(2), _p(3), _p(4)]);

    // Date range: photo-0 and photo-1 only.
    final newest = DateTime.fromMillisecondsSinceEpoch(
      1770000000 * 1000,
      isUtc: true,
    );
    final day = DateTime.utc(newest.year, newest.month, newest.day);
    expect(
      await paths(
        GalleryFilter(
          ai: GalleryAiFilter(text: 'x', keys: [_k(1), _k(0), _k(3)]),
          capturedFrom: day.subtract(const Duration(days: 1)),
          capturedTo: day,
        ),
      ),
      [_p(0), _p(1)],
    );
  });

  test('tag or person alone stays in Capture Date order', () async {
    final keys = [_k(3), _k(0), _k(2)];
    expect(
      await paths(
        GalleryFilter(
          ai: GalleryAiFilter(tag: 'pet', keys: keys),
        ),
      ),
      [_p(0), _p(2), _p(3)],
    );
    expect(
      await paths(
        GalleryFilter(
          ai: GalleryAiFilter(
            persons: const [GalleryPerson(id: 'p', name: 'P', photoCount: 3)],
            keys: keys,
          ),
        ),
      ),
      [_p(0), _p(2), _p(3)],
    );
  });

  test('works with more than 999 keys', () async {
    final keys = [
      for (var i = 0; i < 1200; i++) ('space-a', '/missing/$i.jpg'),
      _k(2),
      _k(1),
    ];
    expect(
      await paths(
        GalleryFilter(
          ai: GalleryAiFilter(text: 't', keys: keys),
        ),
      ),
      [_p(1), _p(2)],
    );
  });

  test('sorted by relevance, text orders by key position', () async {
    final ai = GalleryAiFilter(
      text: 'sunrise',
      keys: [_k(3), _k(0), _k(2), _k(4)],
      byRelevance: true,
    );
    expect(GalleryFilter(ai: ai).ranked, true);
    expect(await paths(GalleryFilter(ai: ai)), [_p(3), _p(0), _p(2), _p(4)]);
    expect(
      (await mirror.queryPage(filter: GalleryFilter(ai: ai)))
          .items
          .map((i) => i.path),
      [_p(3), _p(0), _p(2), _p(4)],
    );
    // without text the flag means nothing: Capture Date order
    final tagOnly =
        GalleryAiFilter(tag: 'x', keys: [_k(3), _k(0)], byRelevance: true);
    expect(GalleryFilter(ai: tagOnly).ranked, false);
    expect(await paths(GalleryFilter(ai: tagOnly)), [_p(0), _p(3)]);
  });

  test('relevance order works with more than 999 keys', () async {
    final keys = [
      for (var i = 0; i < 1200; i++) ('space-a', '/missing/$i.jpg'),
      _k(2),
      _k(1),
    ];
    expect(
      await paths(
        GalleryFilter(
          ai: GalleryAiFilter(text: 't', keys: keys, byRelevance: true),
        ),
      ),
      [_p(2), _p(1)],
    );
  });

  test('activeCount counts text, tag and each person', () {
    const anna = GalleryPerson(id: 'p', name: 'A', photoCount: 1);
    expect(
      const GalleryFilter(
        ai: GalleryAiFilter(text: 't', tag: 'x', persons: [anna]),
      ).activeCount,
      3,
    );
    expect(const GalleryFilter(ai: GalleryAiFilter(tag: 'x')).activeCount, 1);
  });

  group('applyAi', () {
    late GalleryGridController grid;

    setUp(() async {
      grid = GalleryGridController(
        mirror: mirror,
        eraseService: GalleryEraseService(
          mirror,
          FakeGalleryUploadBackend(),
          null,
        ),
      );
      await grid.open();
    });

    test(
      'sends one request with every part and sets the filter',
      () async {
        final seen = <Map<String, dynamic>>[];
        final c = GallerySearchController(
          _service((q) async {
            seen.add(q);
            return [_p(2), _p(0)];
          }),
          mirror,
        );
        const anna = GalleryPerson(id: 'p1', name: 'Anna', photoCount: 2);

        expect(
          await c.applyAi(
              grid, text: 'sunrise', tag: 'beach', persons: const [anna]),
          true,
        );

        expect(seen, [
          // `person` is repeatable: every listed person must appear.
          {'q': 'sunrise', 'tag': 'beach', 'person': ['p1'], 'limit': 1000},
        ]);
        expect(grid.filter.value.ai?.keys, [_k(2), _k(0)]);
        expect(grid.totalCount.value, 2);
      },
    );

    test('keeps the sort order while text stays, and drops it with the text',
        () async {
      final c = GallerySearchController(
        _service((q) async => [_p(2), _p(0)]),
        mirror,
      );
      await c.applyAi(grid, text: 'sunrise');
      expect(grid.filter.value.ai?.byRelevance, false, reason: 'date default');
      await grid.setFilter(grid.filter.value
          .copyWith(ai: grid.filter.value.ai!.withRelevance(true)));
      expect(grid.filter.value.ranked, true);

      await c.applyAi(grid, text: 'sunrise', tag: 'beach');
      expect(grid.filter.value.ranked, true);

      await c.applyAi(grid, tag: 'beach');
      expect(grid.filter.value.ai?.byRelevance, false);
      await c.applyAi(grid, text: 'dawn', tag: 'beach');
      expect(grid.filter.value.ranked, false);
    });

    test('leaves the filter unchanged on failure', () async {
      final c = GallerySearchController(
        _service((q) async => q['q'] == 'bad' ? throw Exception() : [_p(1)]),
        mirror,
      );
      await c.applyAi(grid, tag: 'ok');
      final before = grid.filter.value;

      expect(await c.applyAi(grid, text: 'bad'), false);

      expect(grid.filter.value, before);
    });

    test('the newest call wins over a slower older one', () async {
      final slow = Completer<List<String>>();
      final c = GallerySearchController(
        _service((q) => q['q'] == 'old' ? slow.future : Future.value([_p(4)])),
        mirror,
      );

      final older = c.applyAi(grid, text: 'old');
      await c.applyAi(grid, text: 'new');
      slow.complete([_p(0)]);
      await older;

      expect(grid.filter.value.ai?.text, 'new');
      expect(grid.filter.value.ai?.keys, [_k(4)]);
    });

    test('clearing every part removes the filter without a request', () async {
      var requests = 0;
      final c = GallerySearchController(
        _service((q) async {
          requests++;
          return [_p(1)];
        }),
        mirror,
      );
      await c.applyAi(grid, text: 't');
      await c.applyAi(grid);

      expect(requests, 1);
      expect(grid.filter.value.ai, isNull);
      expect(grid.totalCount.value, 5);
    });

    test('sends the Place and date range the grid filter holds', () async {
      final fake = FakeGalleryService()..hits = [_p(1)];
      final c = GallerySearchController(fake, mirror);
      final day = DateTime.utc(2026, 6, 1);
      await grid.setFilter(grid.filter.value.copyWith(
          place: const GalleryPlaceFilter.locality(2267057,
              label: 'Lisbon, Portugal'),
          capturedFrom: day,
          capturedTo: DateTime.utc(2026, 8, 31)));

      await c.applyAi(grid, text: 'beach');

      final call = fake.lastSearch;
      expect(call.country, isNull);
      expect(call.admin1, isNull);
      expect(call.locality, 2267057);
      expect(call.from, day);
      expect(call.to, DateTime.utc(2026, 8, 31));
      expect(call.utcOffset, DateTime.now().timeZoneOffset.inSeconds);
    });

    test('sends no Place or date once the pills are gone', () async {
      final fake = FakeGalleryService()..hits = [_p(1)];
      final c = GallerySearchController(fake, mirror);
      await grid.setFilter(grid.filter.value.copyWith(
          place: const GalleryPlaceFilter.country('PT'),
          capturedFrom: DateTime.utc(2026, 6, 1)));

      await grid.clearPlace();
      await grid.clearDateRange();
      await c.applyAi(grid, text: 'beach');

      final call = fake.lastSearch;
      expect(call.country, isNull);
      expect(call.from, isNull);
      expect(call.to, isNull);
    });
  });

  group('GalleryAiFilter', () {
    const anna = GalleryPerson(id: 'p1', name: 'Anna', photoCount: 2);
    const ben = GalleryPerson(id: 'p2', name: 'Ben', photoCount: 1);

    test('carries several people, the typed query and a label', () {
      const ai = GalleryAiFilter(
          text: 'beach',
          persons: [anna, ben],
          query: 'Anna and Ben at the beach',
          label: 'From chat');
      expect(ai.persons.map((p) => p.id), ['p1', 'p2']);
      expect(ai.query, 'Anna and Ben at the beach');
      expect(ai.label, 'From chat');
      // The text pill plus one per person.
      expect(const GalleryFilter(ai: ai).activeCount, 3);
      // A chat result set has keys but no text, tag or people: no pills.
      expect(
          const GalleryFilter(
                  ai: GalleryAiFilter(
                      label: 'From chat',
                      keys: [('space-a', '/Photos/photo-0.jpg')]))
              .activeCount,
          0);
    });

    test('equality and hashCode cover people, query and label', () {
      expect(
        const GalleryAiFilter(text: 't', persons: [anna], query: 'q'),
        const GalleryAiFilter(text: 't', persons: [anna], query: 'q'),
      );
      expect(
        const GalleryAiFilter(persons: [anna]) ==
            const GalleryAiFilter(persons: [ben]),
        isFalse,
      );
      expect(
        const GalleryAiFilter(label: 'From chat') ==
            const GalleryAiFilter(text: 'From chat'),
        isFalse,
      );
      expect(
        const GalleryAiFilter(persons: [anna], query: 'q').hashCode,
        const GalleryAiFilter(persons: [anna], query: 'q').hashCode,
      );
    });

    test('withRelevance keeps every other part', () {
      const ai = GalleryAiFilter(
          text: 't', tag: 'x', persons: [anna], query: 'q', label: 'L');
      final ranked = ai.withRelevance(true);
      expect(ranked.text, 't');
      expect(ranked.tag, 'x');
      expect(ranked.persons, [anna]);
      expect(ranked.query, 'q');
      expect(ranked.label, 'L');
      expect(ranked.byRelevance, isTrue);
    });
  });

  group('ask', () {
    late GalleryGridController grid;
    late FakeGalleryService service;
    late GallerySearchController c;

    setUp(() async {
      grid = GalleryGridController(
        mirror: mirror,
        eraseService:
            GalleryEraseService(mirror, FakeGalleryUploadBackend(), null),
      );
      await grid.open();
      service = FakeGalleryService()..hits = [_p(2), _p(0)];
      c = GallerySearchController(service, mirror);
    });

    const lisbon = GalleryPlaceFilter.locality(2267057,
        label: 'Lisbon, Portugal');

    test('applies the text, person, Place and date pills, and searches with '
        'them', () async {
      service.parseAnswer = GalleryParsedQuery(
        text: 'beach',
        persons: const [GalleryPerson(id: 'p1', name: 'Anna', photoCount: 2)],
        place: lisbon,
        capturedFrom: DateTime.utc(2026, 6, 1),
        capturedTo: DateTime.utc(2026, 8, 31),
      );

      final result = await c.ask(grid, 'Anna at the beach in Lisbon');

      expect(result.searchedAsPlainText, isFalse);
      expect(result.succeeded, isTrue);
      final ai = grid.filter.value.ai!;
      expect(ai.text, 'beach');
      expect(ai.persons.map((p) => p.id), ['p1']);
      // FR-014: the typed query is what the field shows again.
      expect(ai.query, 'Anna at the beach in Lisbon');
      expect(grid.filter.value.place, lisbon);
      expect(grid.filter.value.capturedFrom, DateTime.utc(2026, 6, 1));
      expect(grid.filter.value.capturedTo, DateTime.utc(2026, 8, 31));
      expect(ai.keys, [_k(2), _k(0)]);

      // FR-007: Place and the date range go to the server too, so the
      // hit list is the intersection and not just the visual part.
      final call = service.lastSearch;
      expect(call.q, 'beach');
      expect(call.personIds, ['p1']);
      expect(call.locality, 2267057);
      expect(call.from, DateTime.utc(2026, 6, 1));
      expect(call.to, DateTime.utc(2026, 8, 31));
      expect(call.utcOffset, DateTime.now().timeZoneOffset.inSeconds);
    });

    test('a query naming no Place or date leaves neither pill set', () async {
      service.parseAnswer = const GalleryParsedQuery(text: 'snowy house');
      await grid.setFilter(grid.filter.value.copyWith(
          place: const GalleryPlaceFilter.country('PT'),
          capturedFrom: DateTime.utc(2020, 1, 1)));

      final result = await c.ask(grid, 'house in winter');

      expect(result.searchedAsPlainText, isFalse);
      expect(grid.filter.value.place, isNull);
      expect(grid.filter.value.capturedFrom, isNull);
      expect(grid.filter.value.capturedTo, isNull);
      final call = service.lastSearch;
      expect(call.country, isNull);
      expect(call.from, isNull);
      expect(call.to, isNull);
    });

    test('a timeout searches the whole query as plain text', () async {
      service.parseAnswer = TimeoutException('no answer in 5s');

      final result = await c.ask(grid, 'dog in the snow');

      expect(result.searchedAsPlainText, isTrue);
      expect(result.succeeded, isTrue);
      expect(grid.filter.value.ai!.text, 'dog in the snow');
      expect(grid.filter.value.ai!.persons, isEmpty);
      expect(grid.filter.value.ai!.query, 'dog in the snow');
      expect(service.lastSearch.q, 'dog in the snow');
    });

    test('a failing parse also falls back to plain text', () async {
      service.parseAnswer = Exception('502');

      final result = await c.ask(grid, 'dog in the snow');

      expect(result.searchedAsPlainText, isTrue);
      expect(grid.filter.value.ai!.text, 'dog in the snow');
    });

    test('an all-empty answer falls back too', () async {
      service.parseAnswer = const GalleryParsedQuery();

      final result = await c.ask(grid, 'zzz');

      expect(result.searchedAsPlainText, isTrue);
      expect(grid.filter.value.ai!.text, 'zzz');
      expect(grid.filter.value.ai!.persons, isEmpty);
    });

    test('a fallback still reports what could not be resolved', () async {
      // Nothing usable came back, but both names the user typed did not
      // resolve either - and those are reported, not dropped (FR-002).
      service.parseAnswer = const GalleryParsedQuery(
          unresolvedPeople: ['Zoe'], unresolvedPlace: 'Atlantis');

      final result = await c.ask(grid, 'photos of Zoe in Atlantis');

      expect(result.searchedAsPlainText, isTrue);
      expect(grid.filter.value.ai!.text, 'photos of Zoe in Atlantis');
      expect(result.unresolvedPeople, ['Zoe']);
      expect(result.unresolvedPlace, 'Atlantis');
    });

    test('hand back the unresolved names to the caller', () async {
      service.parseAnswer = const GalleryParsedQuery(
        place: lisbon,
        unresolvedPeople: ['Zoe'],
        unresolvedPlace: 'Atlantis',
      );

      final result = await c.ask(grid, 'Zoe in Lisbon and Atlantis');

      expect(result.unresolvedPeople, ['Zoe']);
      expect(result.unresolvedPlace, 'Atlantis');
      // What did resolve is applied as usual.
      expect(grid.filter.value.place, lisbon);
    });

    test('hand back the ambiguous names to the caller', () async {
      // FR-002: "Anna" matched two Persons - both go in as required
      // people, and the result carries the warning for the caller.
      service.parseAnswer = const GalleryParsedQuery(
        text: 'beach',
        persons: [
          GalleryPerson(id: 'a1', name: 'Anna Smith', photoCount: 0),
          GalleryPerson(id: 'a2', name: 'Anna Jones', photoCount: 0),
        ],
        ambiguousPeople: [
          (name: 'Anna', persons: ['Anna Smith', 'Anna Jones']),
        ],
      );

      final result = await c.ask(grid, 'Anna at the beach');

      expect(result.ambiguousPeople.single.name, 'Anna');
      expect(result.ambiguousPeople.single.persons,
          ['Anna Smith', 'Anna Jones']);
      // The warning is not a reason to drop the matches: both are pills.
      expect(grid.filter.value.ai!.persons.map((p) => p.id), ['a1', 'a2']);
    });

    test('the plain-text fallback keeps the ambiguous names too', () async {
      service.parseAnswer = const GalleryParsedQuery(
        unresolvedPeople: ['Zoe'],
        ambiguousPeople: [
          (name: 'Anna', persons: ['Anna Smith', 'Anna Jones']),
        ],
      );

      final result = await c.ask(grid, 'Anna or Zoe at the beach');

      expect(result.searchedAsPlainText, isTrue);
      expect(result.ambiguousPeople.single.name, 'Anna');
      expect(result.ambiguousPeople.single.persons,
          ['Anna Smith', 'Anna Jones']);
    });

    test('a newer ask wins over a slower older one', () async {
      final slow = Completer<GalleryParsedQuery>();
      service.parseAnswer = slow.future;

      final older = c.ask(grid, 'old query');
      service.parseAnswer = const GalleryParsedQuery(text: 'new');
      final newer = await c.ask(grid, 'new query');

      slow.complete(const GalleryParsedQuery(text: 'old'));
      final superseded = await older;

      expect(newer.searchedAsPlainText, isFalse);
      expect(superseded.superseded, isTrue);
      expect(grid.filter.value.ai!.text, 'new');
      expect(grid.filter.value.ai!.keys, [_k(2), _k(0)]);
    });
  });

  group('GalleryService', () {
    /// The device's today the way the service spells it: `YYYY-MM-DD` in the
    /// device's own zone, which is what the agents resolve relative dates
    /// against (contracts/http.md).
    String today() {
      final now = DateTime.now();
      return '${now.year.toString().padLeft(4, '0')}-'
          '${now.month.toString().padLeft(2, '0')}-'
          '${now.day.toString().padLeft(2, '0')}';
    }

    Response<dynamic> parsed(RequestOptions r) => Response(
          requestOptions: r,
          statusCode: 200,
          data: {
            'text': 'beach',
            'tag': null,
            'persons': [
              {'id': 'p1', 'name': 'Anna'},
              {'id': 'p2', 'name': 'Ben'},
            ],
            'place': {
              'level': 'locality',
              'countryCode': 'PT',
              'admin1Code': '14',
              'localityId': 2267057,
              'label': 'Lisbon, Portugal',
            },
            'capturedFrom': '2026-06-01',
            'capturedTo': '2026-08-31',
            'unresolved': {
              'people': ['Zoe'],
              'place': 'Atlantis',
            },
          },
        );

    test('parseQuery posts the query, today and the offset', () async {
      RequestOptions? sent;
      final service = _rawService((options) {
        sent = options;
        return parsed(options);
      });

      final result = await service.parseQuery('Anna at the beach in Lisbon');

      expect(sent!.method, 'POST');
      expect(sent!.path, '/api/v1/photos/query');
      expect(sent!.data, {
        'q': 'Anna at the beach in Lisbon',
        'today': today(),
        'utcOffset': DateTime.now().timeZoneOffset.inSeconds,
      });

      expect(result.text, 'beach');
      expect(result.tag, isNull);
      expect(result.persons.map((p) => (p.id, p.name)),
          [('p1', 'Anna'), ('p2', 'Ben')]);
      expect(result.place?.level, GalleryPlaceLevel.locality);
      expect(result.place?.countryCode, 'PT');
      expect(result.place?.localityId, 2267057);
      expect(result.place?.label, 'Lisbon, Portugal');
      expect(result.capturedFrom, DateTime.utc(2026, 6, 1));
      expect(result.capturedTo, DateTime.utc(2026, 8, 31));
      expect(result.unresolvedPeople, ['Zoe']);
      expect(result.unresolvedPlace, 'Atlantis');
    });

    test('an ambiguous name parses into the typed name and the Persons it '
        'matched', () async {
      final service = _rawService((options) => Response<dynamic>(
            requestOptions: options,
            statusCode: 200,
            data: {
              'text': 'beach',
              'persons': [
                {'id': 'a1', 'name': 'Anna Smith'},
                {'id': 'a2', 'name': 'Anna Jones'},
              ],
              // contracts/http.md: one entry per typed name that matched
              // more than one Person; every listed person is also in
              // `persons`.
              'ambiguous': [
                {
                  'name': 'Anna',
                  'persons': [
                    {'id': 'a1', 'name': 'Anna Smith'},
                    {'id': 'a2', 'name': 'Anna Jones'},
                  ],
                },
              ],
            },
          ));

      final result = await service.parseQuery('Anna at the beach');

      expect(result.ambiguousPeople.single.name, 'Anna');
      expect(result.ambiguousPeople.single.persons,
          ['Anna Smith', 'Anna Jones']);
      expect(result.persons.map((p) => p.name), ['Anna Smith', 'Anna Jones']);
    });

    test('a missing or empty ambiguous reads as no ambiguous names', () {
      // US4/AC3 (missing): an absent field and an empty list mean the same
      // - nothing to warn about.
      expect(GalleryParsedQuery.fromJson({'text': 'beach'}).ambiguousPeople,
          isEmpty);
      expect(
          GalleryParsedQuery.fromJson({
            'text': 'beach',
            'ambiguous': [],
          }).ambiguousPeople,
          isEmpty);
    });

    test('an unusable answer parses to an empty query', () {
      expect(const GalleryParsedQuery().isEmpty, isTrue);
      expect(
          const GalleryParsedQuery(text: 'beach').isEmpty, isFalse);
      expect(
          const GalleryParsedQuery(persons: [
            GalleryPerson(id: 'p', name: 'A', photoCount: 0)
          ]).isEmpty,
          isFalse);
    });

    test('an unavailable gallery is reported as such', () async {
      final service = _rawService((options) => Response<dynamic>(
            requestOptions: options,
            statusCode: 503,
            data: {'error': 'ai-unavailable'},
          ));

      await expectLater(
          service.parseQuery('x'),
          throwsA(isA<GalleryAiUnavailableException>()));
    });

    test('a query the server never answers times out (FR-015)', () async {
      final dio = Dio();
      // A request the interceptor never answers: the server hangs.
      dio.interceptors.add(InterceptorsWrapper(onRequest: (o, h) {}));
      final service = GalleryService(
        FakeSettingsController(),
        FakeLoginController(),
        dio: dio,
        parseQueryTimeout: const Duration(milliseconds: 20),
      );

      await expectLater(
          service.parseQuery('dog in the snow'),
          throwsA(isA<TimeoutException>()));
      expect(GalleryService.defaultParseQueryTimeout,
          const Duration(seconds: 5));
    });

    test('search repeats the person and carries Place and dates', () async {
      RequestOptions? sent;
      final service = _rawService((options) {
        sent = options;
        return Response<dynamic>(
            requestOptions: options,
            statusCode: 200,
            data: {
              'items': [
                {'providerId': 'space-a', 'path': _p(1), 'score': 1},
              ]
            });
      });

      final hits = await service.search(
          q: 'beach',
          tag: 'summer',
          personIds: ['p1', 'p2'],
          from: DateTime.utc(2026, 6, 1),
          to: DateTime.utc(2026, 8, 31),
          utcOffset: 3600,
          country: 'PT',
          admin1: '14',
          locality: 2267057,
          limit: 1000);

      expect(sent!.path, '/api/gallery/search');
      expect(sent!.queryParameters, {
        'q': 'beach',
        'tag': 'summer',
        'person': ['p1', 'p2'],
        'from': '2026-06-01',
        'to': '2026-08-31',
        'utcOffset': DateTime.now().timeZoneOffset.inSeconds,
        'country': 'PT',
        'admin1': '14',
        'locality': '2267057',
        'limit': 1000,
      });
      expect(hits.single.path, _p(1));
    });

    test('search leaves out what was not given', () async {
      RequestOptions? sent;
      final service = _rawService((options) {
        sent = options;
        return Response<dynamic>(
            requestOptions: options, statusCode: 200, data: {'items': []});
      });

      await service.search(q: 'beach');

      expect(sent!.queryParameters, {'q': 'beach'});
    });
  });
}
