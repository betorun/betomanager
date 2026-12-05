package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizePublicPorts(t *testing.T) {
	got, err := NormalizePublicPorts(KindWeb, 8080, []PublicPortSpec{{Protocol: "UDP", Port: 27015}, {Port: 25565}, {Protocol: "udp", Port: 8080}})
	require.NoError(t, err)
	assert.Equal(t, []PublicPortSpec{{ProtocolUDP, 27015}, {ProtocolTCP, 25565}, {ProtocolUDP, 8080}}, got,
		"protocole par défaut tcp ; le port web reste publiable en UDP")

	empty, err := NormalizePublicPorts(KindCron, 0, nil)
	require.NoError(t, err)
	assert.Empty(t, empty, "liste vide : tout retirer, même pour un cron")

	bad := []struct {
		name  string
		kind  string
		ports []PublicPortSpec
	}{
		{"cron", KindCron, []PublicPortSpec{{Port: 1883}}},
		{"port web en tcp", KindWeb, []PublicPortSpec{{Protocol: "tcp", Port: 8080}}},
		{"protocole", KindWorker, []PublicPortSpec{{Protocol: "sctp", Port: 1}}},
		{"numéro", KindWorker, []PublicPortSpec{{Port: 0}}},
		{"numéro haut", KindWorker, []PublicPortSpec{{Port: 65536}}},
		{"doublon", KindService, []PublicPortSpec{{Port: 6379}, {Protocol: "TCP", Port: 6379}}},
		{"trop", KindWorker, []PublicPortSpec{{Port: 1}, {Port: 2}, {Port: 3}, {Port: 4}, {Port: 5}, {Port: 6}}},
	}
	for _, c := range bad {
		_, err := NormalizePublicPorts(c.kind, 8080, c.ports)
		assert.ErrorIs(t, err, ErrPublicPortInvalid, c.name)
	}
	// Même numéro en TCP et en UDP : deux ports distincts.
	_, err = NormalizePublicPorts(KindWorker, 0, []PublicPortSpec{{Port: 53}, {Protocol: "udp", Port: 53}})
	assert.NoError(t, err)
}

func TestPublicPortAddress(t *testing.T) {
	assert.Equal(t, "ports.apps.example.com:31842", PublicPortAddress("ports.apps.example.com", 31842))
	assert.Empty(t, PublicPortAddress("", 31842))
}

func TestNewClusterUsage(t *testing.T) {
	u := NewClusterUsage("default", 10, 5)
	assert.Equal(t, 1768, u.Capacity, "plage 31000-32767")
	assert.Equal(t, 1753, u.Free, "la quarantaine occupe la plage")
	assert.False(t, u.NearlyFull)

	// Alerte à 90 % (1591,2 ports) : actifs et quarantaine comptent ensemble.
	assert.False(t, NewClusterUsage("c", 1500, 91).NearlyFull)
	assert.True(t, NewClusterUsage("c", 1500, 92).NearlyFull)
	full := NewClusterUsage("c", 1768, 3)
	assert.Equal(t, 0, full.Free, "jamais négatif")
	assert.True(t, full.NearlyFull)
}
