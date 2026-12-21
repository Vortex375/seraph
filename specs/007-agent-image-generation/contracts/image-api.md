# Image provider (OpenRouter Image API)

Base URL and key: `OPENAI_BASE_URL` and `OPENAI_API_KEY`. Model: `IMAGE_GENERATION_MODEL_NAME`; empty means off.
Source: [OpenRouter guide](https://openrouter.ai/docs/guides/overview/multimodal/image-generation.md), read 2026-12-21.

## Capabilities: `GET {base}/images/models`

Read on first use and kept while the process runs. From the entry whose `id` is the configured model:

- `supported_parameters.input_references.max`: maximum number of references; missing means none.
- `supported_parameters.aspect_ratio.values`: allowed ratios.

If the request fails or the model isn't listed, the tool fails with that reason, and the next call tries again.

## Generate: `POST {base}/images`

```json
{ "model": "google/gemini-nano-banana-3",
  "prompt": "Anna as an astronaut on the moon …",
  "aspect_ratio": "16:9",
  "input_references": [
    { "type": "image_url", "image_url": { "url": "data:image/jpeg;base64,…" } } ],
  "provider": { "data_collection": "deny" } }
```

`aspect_ratio` and `input_references` are left out when unused. The order of references is: the image being changed, then
the photos grouped by person. The prompt gets a generated line saying which reference shows whom, by number.

Response: `data[0].b64_json` and `data[0].media_type`; `usage.cost` is logged.

| Case | Result |
|---|---|
| Timeout (180 s) or connection error | "The image service did not answer" |
| Status other than 2xx | the provider's `error.message`, shortened to 300 characters |
| 404 on either path | "The configured provider does not offer image generation" |
| No image in the response | "The image service returned no image" |
| Unknown media type or more than 32 MB | error, nothing stored |

No automatic retry. Never log the key, prompt, image data or request body.
