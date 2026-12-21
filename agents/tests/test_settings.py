import pytest

from app.settings import Settings


@pytest.mark.parametrize("value", [None, "", " ", "\t\n"])
def test_blank_image_generation_model_is_unset(monkeypatch: pytest.MonkeyPatch, value: str | None) -> None:
    if value is None:
        monkeypatch.delenv("IMAGE_GENERATION_MODEL_NAME", raising=False)
    else:
        monkeypatch.setenv("IMAGE_GENERATION_MODEL_NAME", value)

    settings = Settings(_env_file=None)

    assert settings.image_generation_model_name is None


def test_image_generation_model_is_configured_separately_from_chat_model(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("CHAT_MODEL_NAME", "chat-model")
    monkeypatch.setenv("IMAGE_GENERATION_MODEL_NAME", "image-model")

    settings = Settings(_env_file=None)

    assert settings.chat_model_name == "chat-model"
    assert settings.image_generation_model_name == "image-model"
