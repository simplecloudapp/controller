package web

import (
	"testing"

	"controller-v2/internal/db"

	"github.com/stretchr/testify/require"
)

const (
	restartTestServerhostA = "00000000-0000-0000-0000-0000000000b1"
	restartTestServerhostB = "00000000-0000-0000-0000-0000000000b2"
	restartTestUnknownA    = "00000000-0000-0000-0000-0000000000f1"
	restartTestUnknownB    = "00000000-0000-0000-0000-0000000000f2"
)

// restartTestServerhost returns a stored serverhost with id and hostName.
func restartTestServerhost(t *testing.T, id, hostName string) db.Serverhost {
	t.Helper()
	serverhost := auditTestServerhost(t)
	serverhost.ID = mustScanUUID(t, id)
	serverhost.HostName = hostName
	return serverhost
}

func TestParseServerhostRestartIDs(t *testing.T) {
	for _, test := range []struct {
		name    string
		ids     []string
		want    []string
		wantErr string
	}{
		{name: "missing", ids: nil, wantErr: "serverhost_ids is required"},
		{name: "empty", ids: []string{}, wantErr: "serverhost_ids is required"},
		{
			name: "invalid UUID", ids: []string{restartTestServerhostA, "not-a-uuid"},
			wantErr: `invalid serverhost_ids: "not-a-uuid" is not a UUID`,
		},
		{name: "blank ID", ids: []string{" "}, wantErr: `invalid serverhost_ids: "" is not a UUID`},
		{
			name: "keeps request order",
			ids:  []string{restartTestServerhostB, restartTestServerhostA},
			want: []string{restartTestServerhostB, restartTestServerhostA},
		},
		{
			name: "drops duplicates after their first appearance",
			ids: []string{
				restartTestServerhostB, restartTestServerhostA,
				restartTestServerhostB, "00000000-0000-0000-0000-0000000000B1", " " + restartTestServerhostA + " ",
			},
			want: []string{restartTestServerhostB, restartTestServerhostA},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ids, err := parseServerhostRestartIDs(test.ids)

			if test.wantErr != "" {
				require.EqualError(t, err, test.wantErr)
				require.Nil(t, ids)
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.want, ids)
		})
	}
}

func TestMatchServerhostRestartTargets(t *testing.T) {
	hostA := restartTestServerhost(t, restartTestServerhostA, "host-a")
	hostB := restartTestServerhost(t, restartTestServerhostB, "host-b")
	stored := []db.Serverhost{hostA, hostB}

	t.Run("returns the serverhosts in request order", func(t *testing.T) {
		targets, unknown := matchServerhostRestartTargets([]string{restartTestServerhostB, restartTestServerhostA}, stored)

		require.Equal(t, []db.Serverhost{hostB, hostA}, targets)
		require.Empty(t, unknown)
	})

	t.Run("names every unknown ID in request order", func(t *testing.T) {
		_, unknown := matchServerhostRestartTargets(
			[]string{restartTestUnknownB, restartTestServerhostA, restartTestUnknownA}, stored)

		require.Equal(t, []string{restartTestUnknownB, restartTestUnknownA}, unknown)
	})

	t.Run("knows no serverhost of an empty network", func(t *testing.T) {
		targets, unknown := matchServerhostRestartTargets([]string{restartTestServerhostA}, nil)

		require.Empty(t, targets)
		require.Equal(t, []string{restartTestServerhostA}, unknown)
	})
}
