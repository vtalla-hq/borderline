#!/usr/bin/env bash
# Creates one ResidencyTest, waits for it and sets the exit code from its result. action.yml
# runs this; it also works by hand. Needs kubectl, jq and a cluster with the Borderline chart.
#
# TEST              ResidencyTest manifest (required)
# BASELINE          file with accepted leaks; without it every leak is new
# ALLOW_INCOMPLETE  true: accept a run that could not check everything
# REPORT            where to write the full report (default borderline-report.json)
#
# Exit codes are those of `borderline run --check`: 0 no new leak, 1 error, 3 refused by the
# safety guard, 4 new leak, 5 incomplete.
set -euo pipefail
ns=borderline-system
kind=residencytests.borderline.vtalla-hq.github.io
report="${REPORT:-borderline-report.json}"
: "${TEST:?TEST must name a ResidencyTest manifest}"
k() { kubectl -n "$ns" "$@"; }

name="ci-$(date +%s)-$RANDOM"
rm -f "$report"
manifest="$(kubectl create --dry-run=client -o json -f "$TEST" |
  jq --arg name "$name" --arg ns "$ns" 'del(.metadata) | .metadata = {name: $name, namespace: $ns}')"
if [ -n "${BASELINE:-}" ]; then
  k create configmap "$name" --from-file=baseline.json="$BASELINE"
  trap 'k delete configmap "$name" --ignore-not-found >/dev/null' EXIT
  manifest="$(jq --arg name "$name" '.spec.baseline = {name: $name}' <<<"$manifest")"
fi
k create -f - <<<"$manifest"

# The Job has its own deadline. The extra time is for waiting behind another test.
minutes="$(k get "$kind" "$name" -o jsonpath='{.spec.timeoutMinutes}')"
if ! k wait "$kind/$name" --for=condition=Finished --timeout="$((minutes + 10))m"; then
  k get "$kind" "$name" -o yaml >&2
  exit 1
fi

status="$(k get "$kind" "$name" -o json | jq .status)"
get() { jq -r "$1" <<<"$status"; }
reason="$(get '.conditions[] | select(.type == "Finished").reason')"

# The report comes after the driver's output, as the log's last block between a line that is
# only "{" and one that is only "}". Lines from stderr can land in between, because the
# container runtime reads the two streams separately; unlike the report's they aren't indented.
log=
if [ -n "$(get '.jobName // ""')" ]; then log="$(k logs "job/$name" -c borderline || true)"; fi
awk '/^\{$/ {b = ""; on = 1} on && /^[ {}]/ {b = b $0 "\n"} /^\}$/ {if (on) last = b; on = 0} END {printf "%s", last}' <<<"$log" >"$report"
if ! jq -e --arg id "$(get '.runID // ""')" '.schema == "borderline.report/v1" and .run.id == $id' "$report" >/dev/null 2>&1; then
  rm -f "$report"
  if [ -n "$log" ]; then
    echo "no report in the log of Job $name, which ends with:" >&2
    tail -n 40 <<<"$log" >&2
  fi
fi

summary="$(
  echo "### Borderline: $(get '.verdict // .phase')"
  echo
  get .message
  if [ -f "$report" ]; then
    jq -r '
      def cell: tostring | gsub("[|\r\n]"; " ");
      def row: "| " + (map(cell) | join(" | ")) + " |";
      def to: if .host != "" then .host else .ip end;
      def left(k): .location[k] | if .grade == "unknown" then "unknown" else "\(.answer) (\(.grade))" end;
      "", "\(.leaks | length) leak(s), \([.leaks[] | select(.new)] | length) new. \(.unreadable | length) item(s) of traffic could not be read.",
      (if .leaks == [] then empty else
        "", "| New | Field | From | To | Left Quebec | Left Canada | Fingerprint |", "|---|---|---|---|---|---|---|",
        (.leaks[] | [(if .new then "**new**" else "accepted" end), .field, .workload, (.destination | to),
          (.destination | left("left_quebec")), (.destination | left("left_canada")), .fingerprint] | row) end),
      (if .unreadable == [] then empty else
        "", "| Not read | From | To |", "|---|---|---|",
        (.unreadable | group_by([.reason, .source.workload, (.destination | to)])[] |
          ["\(.[0].reason) x\(length)", .[0].source.workload, (.[0].destination | to)] | row) end),
      (.incomplete_reasons[] | "", "Not covered: \(.)"),
      "", .notice' "$report"
  else
    echo
    echo "No report was produced."
  fi
)"
echo "$summary"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then echo "$summary" >>"$GITHUB_STEP_SUMMARY"; fi
if [ -n "${GITHUB_OUTPUT:-}" ]; then
  {
    echo "result=$reason"
    echo "run-id=$(get '.runID // ""')"
    echo "new-leaks=$(get '.newLeaks // ""')"
    if [ -f "$report" ]; then echo "report=$report"; fi
  } >>"$GITHUB_OUTPUT"
fi

case "$reason" in
  NoNewLeaks) exit 0 ;;
  NewLeaks) echo "::error::Borderline found a leak that is not in the baseline" && exit 4 ;;
  Incomplete)
    if [ "${ALLOW_INCOMPLETE:-false}" = true ]; then
      echo "::warning::Borderline saw no new leak, but could not check everything"
      exit 0
    fi
    echo "::error::Borderline saw no new leak, but could not check everything" && exit 5
    ;;
  Refused) echo "::error::Borderline refused to run" && exit 3 ;;
  *) echo "::error::the Borderline test failed" && exit 1 ;;
esac
