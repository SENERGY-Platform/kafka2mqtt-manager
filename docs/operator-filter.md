# Operator filter

An instance with `FilterType` `operatorId` forwards the output of one analytics
operator. `Filter` names that output by a pipeline id and an operator id.

## Scope

Describes the `Filter` of `FilterType` `operatorId` and the option
`swapped_filter_id_handling`, as introduced with SNRGY-2174. `deviceId` and
`import_id` filters hold a single id and are not affected.

The order of the two ids is fixed per interface, not across SENERGY. Knowing it
for this field says nothing about another service's field that also joins a
pipeline id and an operator id with `:`; look it up there.

## Order

`Filter` is `<pipeline id>:<operator id>`. The operator id is the operator's node
id in the pipeline, `operators[].id` in the response of analytics-pipeline's
`GET /pipeline/{id}`. The manager builds the instance's `FILTER_QUERY` from it as
`.pipeline_id=="<pipeline id>"and.operator_id=="<operator id>"`.

analytics-flow-engine writes this field in that order
(`pkg/kafka2mqtt-api/api.go`), but its own pipeline request lists operator
outputs in `filterIds` the other way round, as `<operator id>:<pipeline id>`.
Both orders exist in stored data, so a value copied from one place to the other
arrives swapped.

A swapped value that is not caught ends in one of two ways:

- with `verify_input` on, the request fails with 404 `filtered pipeline not found`,
  because the operator id is looked up as a pipeline;
- with `verify_input` off, the instance is created, but its `FILTER_QUERY` matches
  no message and it forwards nothing, without an error anywhere.

## Swap detection

With `verify_input` on, a create (`POST /instances`) or update
(`PUT /instances/{id}`) whose pipeline id is not found gets a second lookup: the
operator id part is fetched as a pipeline with the caller's token. If that
pipeline exists for the caller and has an operator whose id is the pipeline id
part, the filter counts as swapped. Otherwise the request fails as before with
404. The second lookup only diagnoses: if it fails, because analytics-pipeline is
unreachable or answers 200 with a body that is no pipeline, a warning
`can't check operator filter for swapped ids` is logged and the request fails as
before with 404.

A correct filter costs no extra request; the second lookup only runs after the
first one failed.

There is no detection

- with `verify_input` off, because then no pipeline is looked up at all;
- when `startup_ensure_deployed` recreates missing instances at start. Stored
  instances are deployed as they are, so a stored swapped filter keeps failing
  silently, as it did before, instead of stopping the start.

## `swapped_filter_id_handling`

Environment variable `SWAPPED_FILTER_ID_HANDLING`. Decides what happens to a
detected swapped filter:

| Value | Effect |
|---|---|
| `reject` (default, also when empty) | 400 with `filter "<received>" looks like "<operator id>:<pipeline id>"; this field expects "<pipeline id>:<operator id>"` |
| `correct` | the ids are swapped back, the instance is deployed and stored with the corrected `Filter`, and the create response returns it |

Any other value stops the start with
`unknown swapped_filter_id_handling "<value>", expected "reject" or "correct"`.

Both values log a warning with the received filter and the handling,
`swapped operator filter rejected` or `swapped operator filter corrected`; the
latter also carries `corrected_filter`.
