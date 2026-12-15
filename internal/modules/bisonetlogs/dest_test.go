package bisonetlogs

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyS3Validation(t *testing.T) {
	s := func(v string) *string { return &v }
	ok := &S3Input{Endpoint: s("https://s3.fr-par.scw.cloud/"), Region: s("fr-par"), Bucket: s("journal-bisonet"),
		Prefix: s("/bisonet/prod/"), AccessKeyID: s("SCWABCDEFGH1234"), SecretAccessKey: s("secret")}
	st, keys, err := applyS3(S3Settings{}, secrets{}, ok)
	require.NoError(t, err)
	assert.Equal(t, "s3.fr-par.scw.cloud", st.Endpoint, "https:// et / retirés")
	assert.Equal(t, "bisonet/prod", st.Prefix)
	assert.Equal(t, "…1234", st.AccessKeyHint, "seulement la fin de la clé")
	assert.Equal(t, "secret", keys.SecretKey)

	// Modification partielle : les clés gardées si absentes.
	st2, keys2, err := applyS3(st, keys, &S3Input{Prefix: s("autre")})
	require.NoError(t, err)
	assert.Equal(t, "autre", st2.Prefix)
	assert.Equal(t, keys, keys2)

	for name, tc := range map[string]struct {
		in   *S3Input
		want error
	}{
		"point d'accès local":  {&S3Input{Endpoint: s("localhost:9000"), Bucket: s("b-ok"), AccessKeyID: s("a"), SecretAccessKey: s("b")}, ErrS3Endpoint},
		"point d'accès privé":  {&S3Input{Endpoint: s("10.0.0.5"), Bucket: s("b-ok"), AccessKeyID: s("a"), SecretAccessKey: s("b")}, ErrS3Endpoint},
		"point d'accès http":   {&S3Input{Endpoint: s("http://s3.example.com"), Bucket: s("b-ok"), AccessKeyID: s("a"), SecretAccessKey: s("b")}, ErrS3Endpoint},
		"point d'accès chemin": {&S3Input{Endpoint: s("s3.example.com/x"), Bucket: s("b-ok"), AccessKeyID: s("a"), SecretAccessKey: s("b")}, ErrS3Endpoint},
		"bucket":               {&S3Input{Bucket: s("Bad_Bucket"), AccessKeyID: s("a"), SecretAccessKey: s("b")}, ErrS3Bucket},
		"bucket vide":          {&S3Input{AccessKeyID: s("a"), SecretAccessKey: s("b")}, ErrS3Bucket},
		"préfixe":              {&S3Input{Bucket: s("b-ok"), Prefix: s("a/../b"), AccessKeyID: s("a"), SecretAccessKey: s("b")}, ErrS3Prefix},
		"région":               {&S3Input{Bucket: s("b-ok"), Region: s("EU WEST"), AccessKeyID: s("a"), SecretAccessKey: s("b")}, ErrS3Region},
		"clés":                 {&S3Input{Bucket: s("b-ok"), AccessKeyID: s("a")}, ErrS3Keys},
	} {
		_, _, err := applyS3(S3Settings{}, secrets{}, tc.in)
		assert.ErrorIs(t, err, tc.want, name)
	}
}

func TestSplitBatches(t *testing.T) {
	evs := make([]Event, 2500)
	for i := range evs {
		evs[i] = Event{ID: "e", Seq: int64(i + 1)}
	}
	bs := split(evs, true)
	require.Len(t, bs, 3)
	assert.Len(t, bs[0].Events, BatchEvents)
	assert.Equal(t, int64(1001), bs[1].first())
	assert.Equal(t, int64(2500), bs[2].last())
	assert.True(t, bs[0].Gap, "le trou est signalé sur le premier lot")
	assert.False(t, bs[1].Gap)

	// Taille : 1 Mo au plus par lot ; un événement plus gros part seul.
	big := strings.Repeat("x", 600<<10)
	bs = split([]Event{{Seq: 1, Reason: big}, {Seq: 2, Reason: big}, {Seq: 3, Reason: strings.Repeat("y", 2<<20)}, {Seq: 4}}, false)
	require.Len(t, bs, 4)
	for i, b := range bs {
		assert.Len(t, b.Events, 1)
		assert.Equal(t, int64(i+1), b.first())
	}
}

func TestObjectKey(t *testing.T) {
	at := time.Date(2026, 12, 15, 17, 4, 5, 0, time.UTC)
	b := batch{Events: []Event{{Seq: 10}, {Seq: 42}}}
	assert.Equal(t, "bisonet/configuration/2026/12/15/17/10-42.ndjson.gz", objectKey("bisonet", "configuration", at, b, false))
	assert.Equal(t, "configuration/test/20261215T170405Z.ndjson.gz", objectKey("", "configuration", at, b, true))
}
