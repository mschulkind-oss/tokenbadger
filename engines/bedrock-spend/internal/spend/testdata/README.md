# Cloud-usage consumer fixtures

## Extraction-local legacy fixtures

The legacy emitted journal and historical generic v1 example are retained here so
this accounting module tests independently of an enclosing backplane checkout.
The enclosing repository separately checks the legacy emitted bytes against the
original recorder fixture and checks its complete brief/dispatch mirror against
the retained JSON example. This preserves both regressions without a runtime or
test dependency outside the extracted project.

```text
legacy-metadata-emitted.jsonl — eight rows emitted by the legacy TypeScript recorder
cloud-usage-v1-example.json — complete JSON example from the historical generic v1 brief
```

## Independent generic producer fixture

The synthetic JSONL fixture was emitted by dotfiles' independent Claude adapter
and Python append helper, not by this collector or its legacy reference recorder.
It comes from dotfiles commit `514705c`:

```text
yolo-packs/matt-mods/mods/cloud-usage/tests/fixtures/requests.jsonl
```

It contains ten offline mock records for supported cloud providers, unknown
provider reasons and nullable identities. It contains no real request, prompt,
credential or paid invocation. The native consumer tests read this committed
fixture without requiring dotfiles source or its runtime implementation.

Refresh it from the producer's emitted data after a deliberate interface change;
do not silently regenerate it using the legacy consumer-specific producer.
