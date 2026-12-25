package web

import (
	"reflect"
	"testing"

	"controller-v2/internal/db"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestPersistentServerListParamsMapsFiltersAndPermissionScope(t *testing.T) {
	persistentServerID := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	blueprintID := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	serverhostID := pgtype.UUID{Bytes: [16]byte{3}, Valid: true}
	allowedID := pgtype.UUID{Bytes: [16]byte{4}, Valid: true}
	filters := persistentServerListFilters{
		PersistentServerIDs: []pgtype.UUID{persistentServerID},
		Names:               []string{"lobby"},
		Types:               []string{"PROXY"},
		Tags:                []string{"public"},
		Active:              true,
		ActiveSet:           true,
		SourceTypes:         []string{"blueprint"},
		BlueprintIDs:        []pgtype.UUID{blueprintID},
		ServerhostIDs:       []pgtype.UUID{serverhostID},
		Pagination: listPagination{
			Enabled: true,
			Limit:   25,
			Offset:  50,
		},
	}

	got := persistentServerListParams(filters, false, []pgtype.UUID{allowedID})
	want := db.ListPersistentServersWithFiltersParams{
		PersistentServerIds: []pgtype.UUID{persistentServerID},
		Names:               []string{"lobby"},
		Types:               []string{"PROXY"},
		Tags:                []string{"public"},
		ActiveSet:           true,
		Active:              true,
		SourceTypes:         []string{"blueprint"},
		BlueprintIds:        []pgtype.UUID{blueprintID},
		ServerhostIds:       []pgtype.UUID{serverhostID},
		AllowAll:            false,
		AllowedIds:          []pgtype.UUID{allowedID},
		LimitEnabled:        true,
		PageLimit:           25,
		PageOffset:          50,
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("params = %#v, want %#v", got, want)
	}
}
