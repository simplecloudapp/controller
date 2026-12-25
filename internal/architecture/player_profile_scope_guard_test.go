package architecture_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Proxies report player profiles without verification, so a network may only
// see the profile rows its own logins recorded plus rows without a network.
// Every mention of player_profiles in db/queries, other than the target of an
// INSERT, counts as a read and must carry the filter
// "(network_id = ... OR network_id IS NULL)" on the alias it reads.

var (
	queryNamePattern      = regexp.MustCompile(`(?m)^-- name: (\w+)`)
	sqlCommentPattern     = regexp.MustCompile(`--[^\n]*`)
	profileMentionPattern = regexp.MustCompile(`(?i)(?:\bpublic\.)?"?\bplayer_profiles\b"?(?:\s+(?:AS\s+)?(\w+))?`)
	insertTargetPattern   = regexp.MustCompile(`(?i)\bINSERT\s+INTO\s+$`)
)

// Words that can follow the table name where an alias would otherwise stand.
var sqlKeywordsAfterTable = map[string]bool{
	"where": true, "on": true, "order": true, "group": true, "limit": true,
	"join": true, "left": true, "inner": true, "cross": true,
}

type unscopedProfileRead struct {
	file  string
	query string
}

func TestPlayerProfileReadsApplyNetworkFilterRepository(t *testing.T) {
	violations, err := findUnscopedProfileReads(resolveRepositoryRoot(t))
	if err != nil {
		t.Fatalf("scan queries: %v", err)
	}
	if len(violations) == 0 {
		return
	}

	var details strings.Builder
	for _, violation := range violations {
		fmt.Fprintf(&details, "\n%s: %s", violation.file, violation.query)
	}
	t.Fatalf(
		"player profile guard found %d read(s) of player_profiles without "+
			"\"(network_id = ... OR network_id IS NULL)\" on the read alias:%s",
		len(violations),
		details.String(),
	)
}

func TestPlayerProfileReadsApplyNetworkFilterRejectsUnscopedReads(t *testing.T) {
	tests := []struct {
		name string
		sql  string
	}{
		{
			name: "no filter",
			sql: `-- name: FindByName :one
SELECT * FROM player_profiles WHERE name = $1;
`,
		},
		{
			name: "schema-qualified table",
			sql: `-- name: FindByName :one
SELECT * FROM public.player_profiles WHERE name = $1;
`,
		},
		{
			name: "quoted table",
			sql: `-- name: FindByName :one
SELECT * FROM "player_profiles" WHERE name = $1;
`,
		},
		{
			name: "comma join",
			sql: `-- name: FindByName :one
SELECT pp.* FROM network_players np, player_profiles pp
WHERE pp.player_id = np.player_id AND pp.name = $1;
`,
		},
		{
			name: "only the parent table",
			sql: `-- name: FindByName :one
SELECT * FROM ONLY player_profiles WHERE name = $1;
`,
		},
		{
			name: "filter on another alias",
			sql: `-- name: FindByName :one
SELECT pp.* FROM network_players np
JOIN player_profiles pp ON pp.player_id = np.player_id
    AND (np.network_id = $1 OR np.network_id IS NULL);
`,
		},
		{
			name: "filter only in a comment",
			sql: `-- name: FindByName :one
-- (network_id = $1 OR network_id IS NULL)
SELECT * FROM player_profiles WHERE name = $1;
`,
		},
		{
			name: "second read without its own filter",
			sql: `-- name: FindByName :one
SELECT pp.* FROM player_profiles pp
WHERE (pp.network_id = $1 OR pp.network_id IS NULL)
  AND pp.name IN (SELECT name FROM player_profiles);
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := writeFixtureRepository(t, map[string]string{
				"db/queries/profiles.sql": tt.sql,
			})
			violations, err := findUnscopedProfileReads(root)
			if err != nil {
				t.Fatalf("scan fixture queries: %v", err)
			}
			wantViolation := unscopedProfileRead{file: filepath.Join("db", "queries", "profiles.sql"), query: "FindByName"}
			if len(violations) != 1 || violations[0] != wantViolation {
				t.Fatalf("violations = %#v, want one FindByName violation", violations)
			}
		})
	}
}

func TestPlayerProfileReadsApplyNetworkFilterAllowsScopedReadsAndInserts(t *testing.T) {
	root := writeFixtureRepository(t, map[string]string{
		"db/queries/profiles.sql": `-- name: CreateProfile :one
INSERT INTO player_profiles (player_id, network_id, name) VALUES ($1, $2, $3) RETURNING *;

-- name: ListProfiles :many
SELECT pp.* FROM player_profiles pp
WHERE (pp.network_id = sqlc.arg(network_id) OR pp.network_id IS NULL);

-- name: ListNames :many
SELECT latest.name FROM network_players np
LEFT JOIN LATERAL (
    SELECT name FROM player_profiles
    WHERE player_id = np.player_id
      AND (network_id = np.network_id OR network_id IS NULL)
) latest ON true;
`,
	})

	violations, err := findUnscopedProfileReads(root)
	if err != nil {
		t.Fatalf("scan fixture queries: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("violations = %#v, want scoped reads and inserts allowed", violations)
	}
}

func findUnscopedProfileReads(root string) ([]unscopedProfileRead, error) {
	queryDir := filepath.Join(root, "db", "queries")
	paths, err := filepath.Glob(filepath.Join(queryDir, "*.sql"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)

	var violations []unscopedProfileRead
	for _, path := range paths {
		source, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		relativePath, err := filepath.Rel(root, path)
		if err != nil {
			return nil, fmt.Errorf("resolve relative path for %s: %w", path, err)
		}
		for _, query := range unscopedProfileQueries(string(source)) {
			violations = append(violations, unscopedProfileRead{file: relativePath, query: query})
		}
	}
	return violations, nil
}

// unscopedProfileQueries returns the names of the queries in source whose
// filter is missing between a read of player_profiles and the next read in the
// same query.
func unscopedProfileQueries(source string) []string {
	nameMatches := queryNamePattern.FindAllStringSubmatchIndex(source, -1)
	var unscoped []string
	for i, nameMatch := range nameMatches {
		end := len(source)
		if i+1 < len(nameMatches) {
			end = nameMatches[i+1][0]
		}
		name := source[nameMatch[2]:nameMatch[3]]
		body := sqlCommentPattern.ReplaceAllString(source[nameMatch[1]:end], "")
		if !profileReadsAreScoped(body) {
			unscoped = append(unscoped, name)
		}
	}
	return unscoped
}

func profileReadsAreScoped(body string) bool {
	reads := profileReads(body)
	for i, read := range reads {
		end := len(body)
		if i+1 < len(reads) {
			end = reads[i+1][0]
		}
		alias := ""
		if read[2] >= 0 {
			alias = body[read[2]:read[3]]
		}
		if sqlKeywordsAfterTable[strings.ToLower(alias)] {
			alias = ""
		}
		if !networkFilterPattern(alias).MatchString(body[read[1]:end]) {
			return false
		}
	}
	return true
}

// profileReads returns the submatch indexes of every mention of
// player_profiles in body that is not the target of an INSERT.
func profileReads(body string) [][]int {
	var reads [][]int
	for _, mention := range profileMentionPattern.FindAllStringSubmatchIndex(body, -1) {
		if insertTargetPattern.MatchString(body[:mention[0]]) {
			continue
		}
		reads = append(reads, mention)
	}
	return reads
}

func networkFilterPattern(alias string) *regexp.Regexp {
	column := `network_id`
	if alias != "" {
		column = regexp.QuoteMeta(alias) + `\.network_id`
	}
	return regexp.MustCompile(`(?i)\(\s*` + column + `\s*=\s*\S+\s+OR\s+` + column + `\s+IS\s+NULL\s*\)`)
}
