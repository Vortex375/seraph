# testdata

## subsonic-rest-api-1.16.1.xsd

The official Subsonic REST API 1.16.1 XML schema (`version="1.16.1"`,
targetNamespace `http://subsonic.org/restapi`), vendored verbatim for the
conformance tests in `../conformance_test.go`.

### Provenance

The schema ships with the Subsonic server 1.16.1 API distribution
(subsonic.org). It was fetched verbatim from a vendored copy of that official
file:

- Source: <https://raw.githubusercontent.com/ironsmile/euterpe/master/src/webserver/subsonic/subsonic-rest-api-1.16.1.xsd>
  (repository `ironsmile/euterpe`, commit
  `8be60f5ebe85a1f99aa61579d20983df8f4e80f6`, 2024-04-21).
- Cross-checked byte-for-byte against an independent vendored copy of the same
  official file at
  <https://raw.githubusercontent.com/lklynet/aurral/main/.tests/subsonic/schemas/subsonic-rest-api-1.16.1.xsd>
  (repository `lklynet/aurral`); the two differ only in line-wrapping of the
  root `<xs:schema>` element, i.e. they are semantically identical.

The file is committed unmodified.

### How the conformance tests validate against it

No dependable pure-Go XSD validator library exists, so `conformance_test.go`
carries a small structural validator *derived from this XSD* (no cgo, no
libxml2, no new module dependency): it parses this file and enforces, for the
`subsonic-response` envelope and everything reachable from it, the element
names, nesting, cardinalities (minOccurs/maxOccurs), attribute names, required
attributes and simple-type constraints (string/int/long/boolean/dateTime/float,
enumerations, patterns and inclusive ranges) declared here.

Documented relaxations, both required by OpenSubsonic compatibility:

- **Unknown attributes and unknown child elements are tolerated** as
  OpenSubsonic extensions (e.g. the `openSubsonic`, `type`, `serverVersion`
  attributes and the `openSubsonicExtensions` element Seraph advertises).
  Known elements, attributes and types are still enforced strictly, and a
  negative-control test proves the validator rejects genuinely wrong
  envelopes (missing required attributes, type violations, enum violations,
  more than one payload element).
- **Empty `dateTime` attribute values are accepted**: Seraph renders zero
  times as the empty string (e.g. `starred=""`), which strict XSD would
  reject but every real Subsonic server emits.
- **`MusicFolder.id` is validated as a string, not an `xs:int`**: the
  official schema declares the music folder id an integer, but Seraph keys
  Music Folders by their 24-hex ObjectID (contracts/subsonic-api.md "Id
  formats", research.md R6 - the same deviation
  `music/music/browse_integration_test.go` documents). The contract wins;
  the validator relaxes only this one attribute.

### JSON/XML field parity

The parity check compares the field names (elements and attributes) of the
`f=xml` and `f=json` renderings of one call. Two asymmetries of the shared
`subsonic/spec` package are ignored, because they are rendering artifacts
rather than field-set differences: JSON fields without `omitempty` render
as `null` when empty while XML omits them, and chardata fields (e.g.
`Genre.Name`) carry the JSON key `value` with no XML element name.