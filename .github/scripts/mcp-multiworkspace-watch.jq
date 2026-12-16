# Finds the upstream movement between the last notice (.since) and the time
# of the run (.now), and writes the text of the tracking issue.
#
# Input: the JSON that mcp-multiworkspace-watch.sh builds (see
# testdata/upstream.json). .since is null in the first run.
# Output: {moved, movements, comment, body}.
#
# The text never has "@login" or a clickable link to multica-ai/multica:
# GitHub notifies the user of a mention and adds a reference to the timeline
# of a linked issue or PR. Logins and links go in code spans.

def ts: fromdateiso8601;

# true if the time t is in the window (since, now].
def in_window($since; $now): . != null and ts > $since and ts <= $now;

def state_text($s):
  {"closed": "cerrado", "reopened": "reabierto", "merged": "mergeado"}[$s];

# A value from upstream (a tag, a login) can have a backtick or a line break.
# They are removed: they could close the code span.
def code: "`" + (tostring | gsub("[`\r\n]"; "")) + "`";

def maintainer: .author_association as $a | ["OWNER", "MEMBER", "COLLABORATOR"] | index($a) != null;

# Releases (not drafts) that mention the topic. The notes are a changelog
# with one change per line. A line counts if it has the topic and the context
# (mcp or oauth), or a reference to the watched issue or PR. A line with only
# the topic is about another part of Multica (daemon, web, GitHub app).
def topic_releases:
  .topic_pattern as $topic
  | .context_pattern as $context
  | "#(\(.issue.number)|\(.pr.number))\\b" as $refs
  | [.releases[]
     | select(.draft != true and .published_at != null)
     | select(((.name // "") + "\n" + (.body // "")) | split("\n")
              | any(.[]; (test($topic; "i") and test($context; "i")) or test($refs)))];

(.now | ts) as $now
| (if .since == null then null else .since | ts end) as $since_ts
| (.since // .now) as $marker
| . as $in

| (if $since_ts == null then [] else
    # Issue and PR state changes. A merge also makes a "closed" event at the
    # same second: only "merged" is reported.
    ( [ ("Issue" as $kind | $in.issue as $item | $in.issue_events[] | {kind: $kind, item: $item, e: .}),
        ("PR" as $kind | $in.pr as $item | $in.pr_events[] | {kind: $kind, item: $item, e: .}) ]
      | map(select(.e.event == "closed" or .e.event == "reopened" or .e.event == "merged"))
      | map(select(.e.created_at | in_window($since_ts; $now)))
      | (map(select(.e.event == "merged") | .e.created_at)) as $merges
      | map(select(.e.created_at as $t
                   | (.kind == "PR" and .e.event == "closed" and ($merges | index($t) != null)) | not))
      | map({kind: "state", at: .e.created_at,
             text: "\(.kind) `#\(.item.number)`: \(state_text(.e.event)) por \(.e.actor.login // "desconocido" | code)",
             url: .item.html_url}) )
    + ( $in.pr_reviews
        | map(select(.state != "PENDING" and (.submitted_at | in_window($since_ts; $now))))
        | map({kind: "review", at: .submitted_at,
               text: "PR `#\($in.pr.number)`: revisión \(.state) de \(.user.login | code) (\(.author_association))",
               url: .html_url}) )
    + ( [ ("Issue" as $kind | $in.issue as $item | $in.issue_comments[] | {kind: $kind, item: $item, c: .}),
          ("PR" as $kind | $in.pr as $item | $in.pr_comments[] | {kind: $kind, item: $item, c: .}) ]
        | map(select((.c | maintainer) and (.c.created_at | in_window($since_ts; $now))))
        | map({kind: "comment", at: .c.created_at,
               text: "\(.kind) `#\(.item.number)`: comentario de \(.c.user.login | code) (\(.c.author_association))",
               url: .c.html_url}) )
    + ( $in | topic_releases
        | map(select(.published_at | in_window($since_ts; $now)))
        | map({kind: "release", at: .published_at,
               text: "Release \(.tag_name | code) menciona el tema",
               url: .html_url}) )
    | sort_by(.at)
  end) as $movements

| ($movements | length > 0) as $moved
| (if $moved then .now else $marker end) as $new_marker

| (if .issue.state == "open" then "abierto" else "cerrado" end) as $issue_state
| (if .pr.merged then "mergeado"
   elif .pr.state == "open" then (if .pr.draft then "abierto (borrador)" else "abierto" end)
   else "cerrado sin merge" end) as $pr_state
| ([.pr_reviews[] | select(.state != "PENDING")] | length) as $reviews
| ([.issue_comments[] | select(maintainer and (.created_at | ts) <= $now)] | length) as $issue_mc
| ([.pr_comments[] | select(maintainer and (.created_at | ts) <= $now)] | length) as $pr_mc
| ($in | topic_releases | map(select((.published_at | ts) <= $now))) as $releases

| ([ "## Estado actual",
     "",
     "- Issue `#\(.issue.number)`: \($issue_state). \(.issue.html_url | code)",
     "- PR `#\(.pr.number)`: \($pr_state). \(.pr.html_url | code)",
     "- Revisiones del PR: \($reviews).",
     "- Comentarios de maintainers (OWNER, MEMBER o COLLABORATOR): issue \($issue_mc), PR \($pr_mc).",
     "- Releases que mencionan el tema: \(if $releases == [] then "ninguno" else ($releases | map(.tag_name | code) | join(", ")) end)."
   ] | join("\n")) as $status

| {
    moved: $moved,
    movements: $movements,
    comment: (if $moved then
      ([ "Movimiento upstream entre \($marker) y \(.now) (UTC):",
         "" ]
       + ($movements | map("- \(.at): \(.text). \(.url | code)"))
       + [ "", $status ]
      | join("\n"))
    else null end),
    body: ([ "Este issue sigue el soporte de varios workspaces en el MCP oficial de Multica (`multica-ai/multica`).",
             "",
             "El workflow `upstream-mcp-multiworkspace-watch` revisa upstream una vez por día. Agrega un comentario y actualiza este cuerpo sólo cuando hay movimiento. Ver `docs/upstream-watch.md`.",
             "",
             "Los links a `multica-ai/multica` van como texto: un link a un issue o a un PR agrega una referencia en el issue o PR de upstream.",
             "",
             $status,
             "",
             "<!-- \(.marker_key) last-notice: \($new_marker) -->",
             "" ] | join("\n"))
  }
