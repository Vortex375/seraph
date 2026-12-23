from spaces.access import SpaceScope, _normalize_path, _path_allowed, filter_allowed_documents, to_space_location


def test_normalize_path_handles_root_and_empty() -> None:
    assert _normalize_path("") == "/"
    assert _normalize_path("/") == "/"
    assert _normalize_path("/team/docs") == "/team/docs"
    assert _normalize_path("team/docs") == "/team/docs"
    assert _normalize_path("/team/docs/") == "/team/docs"


def test_path_allowed_root_scope_allows_any_normalized_path() -> None:
    assert _path_allowed("/", "/") is True
    assert _path_allowed("/", "/a") is True
    assert _path_allowed("/", "/team/docs/spec.md") is True


def test_path_allowed_exact_prefix_match() -> None:
    assert _path_allowed("/team/docs", "/team/docs") is True
    assert _path_allowed("/team/docs/", "/team/docs") is True
    assert _path_allowed("/team/docs", "team/docs") is True


def test_path_allowed_nested_paths() -> None:
    assert _path_allowed("/team/docs", "/team/docs/spec.md") is True
    assert _path_allowed("/team/docs", "/team/docs/archive/spec.md") is True


def test_path_allowed_rejects_prefix_boundary_escape() -> None:
    assert _path_allowed("/team/docs", "/team/docs-archive/spec.md") is False


def test_path_allowed_rejects_path_traversal() -> None:
    assert _path_allowed("/team/docs", "/team/docs/../private/spec.md") is False


def test_filter_allowed_documents_keeps_matching_provider_prefix() -> None:
    scopes = [SpaceScope(space="team-files", provider_id="provider-a", path_prefix="/team/docs")]
    docs = [
        {"provider_id": "provider-a", "path": "/team/docs/spec.md"},
        {"provider_id": "provider-a", "path": "/private/spec.md"},
    ]

    allowed = filter_allowed_documents(scopes, docs)

    assert allowed == [{"provider_id": "provider-a", "path": "/team/docs/spec.md"}]


def test_filter_allowed_documents_rejects_path_traversal_escape() -> None:
    scopes = [SpaceScope(space="team-files", provider_id="provider-a", path_prefix="/team/docs")]
    docs = [
        {"provider_id": "provider-a", "path": "/team/docs/../private/spec.md"},
    ]

    allowed = filter_allowed_documents(scopes, docs)

    assert allowed == []


def test_filter_allowed_documents_rejects_prefix_boundary_escape() -> None:
    scopes = [SpaceScope(space="team-files", provider_id="provider-a", path_prefix="/team/docs")]
    docs = [
        {"provider_id": "provider-a", "path": "/team/docs-archive/spec.md"},
    ]

    allowed = filter_allowed_documents(scopes, docs)

    assert allowed == []


def test_space_named_like_another_physical_provider_sees_nothing_of_it() -> None:
    # The Space "data" maps into the physical provider "physical-b"; documents of the physical
    # provider "data" belong to another Space and must not be visible through this one.
    scopes = [SpaceScope(space="data", provider_id="physical-b", path_prefix="/")]
    docs = [{"provider_id": "data", "path": "/secret.md"}]

    assert filter_allowed_documents(scopes, docs) == []
    assert to_space_location(scopes, "data", "/secret.md") is None


def test_to_space_location_translates_physical_to_space_coordinates() -> None:
    scopes = [SpaceScope(space="alice-files", provider_id="data", path_prefix="/alice")]

    assert to_space_location(scopes, "data", "/alice/notes.md") == ("alice-files", "/notes.md")
    assert to_space_location(scopes, "data", "/alice/archive/x.md") == ("alice-files", "/archive/x.md")
    assert to_space_location(scopes, "data", "/alice") == ("alice-files", "/")


def test_to_space_location_drops_sibling_prefix_and_other_providers() -> None:
    scopes = [SpaceScope(space="alice-files", provider_id="data", path_prefix="/alice")]

    assert to_space_location(scopes, "data", "/alice2/notes.md") is None
    assert to_space_location(scopes, "other", "/alice/notes.md") is None
    assert to_space_location(scopes, "data", "/alice/../bob/notes.md") is None


def test_to_space_location_root_scope_keeps_path_and_first_match_wins() -> None:
    scopes = [
        SpaceScope(space="a-space", provider_id="data", path_prefix="/"),
        SpaceScope(space="b-space", provider_id="data", path_prefix="/docs"),
    ]

    assert to_space_location(scopes, "data", "/docs/x.md") == ("a-space", "/docs/x.md")
    assert to_space_location(list(reversed(scopes)), "data", "/docs/x.md") == ("b-space", "/x.md")
