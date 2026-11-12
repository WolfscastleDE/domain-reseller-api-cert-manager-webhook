Manifests for the conformance suite (`make test-conformance`).

`config.json` is passed as the solver config. `api-key.yaml` (the Secret with
the API key) is generated from `DRAPI_API_KEY` by the Makefile, deleted after
the run and ignored by git. Never commit it.
