// Package bisonet : connexion gRPC au plan de contrôle Bisonet (mTLS, identité
// de service Bisocloud). Le contrat est la copie de proto/ (make bisonet-proto) ;
// le code généré est dans bisonetv2.
package bisonet

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// Client : connexion au control. CloudSync : appels de la plateforme
// (événements, clés) ; Admin : appels pour une personne, avec un contexte
// passé par WithActingUser. La langue de la requête (accept-language) et la
// personne sont jointes à chaque appel par les intercepteurs.
type Client struct {
	Conn      *grpc.ClientConn
	CloudSync bisonetv2.CloudSyncServiceClient
	Admin     bisonetv2.AdminServiceClient
	// Policy : règles d'accès (validation, évaluation, simulation, retour
	// arrière, politique compilée signée) ; pour une personne, comme Admin.
	Policy bisonetv2.PolicyEngineServiceClient
	// Network : DNS et routes approuvées ; pour une personne, comme Admin.
	Network bisonetv2.NetworkServiceClient
	// Crypto : renouvellement du certificat de service (plateforme).
	Crypto bisonetv2.CryptoServiceClient
	// Certs : certificat client courant (nil en clair) ; partagé par toutes
	// les connexions du processus qui ont le même certificat.
	Certs *CertSource
}

// Dial : connexion paresseuse (aucun appel réseau ici ; la première RPC
// établit la connexion et les suivantes se reconnectent seules).
func Dial(cfg configs.BisonetConfig) (*Client, error) {
	return dial(cfg)
}

// DialPlatform : connexion du back-office, avec son propre certificat de
// service (platform_cert_file, « bisocloud-ops ») s'il est configuré, celui
// de la console sinon. Pour les gestes réservés à l'exploitation
// (suspension, recherche entre organisations, changement d'offre) : jamais
// de personne agissante sur ces appels (le control les refuse), la personne
// de l'équipe passe par WithStaff.
func DialPlatform(cfg configs.BisonetConfig) (*Client, error) {
	if cfg.PlatformCertFile != "" || cfg.PlatformKeyFile != "" {
		cfg.CertFile, cfg.KeyFile = cfg.PlatformCertFile, cfg.PlatformKeyFile
	}
	return dial(cfg)
}

func dial(cfg configs.BisonetConfig) (*Client, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		return nil, errors.New("bisonet: endpoint missing")
	}
	creds, certs, err := transportCredentials(cfg, endpoint)
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(endpoint,
		grpc.WithTransportCredentials(creds),
		// Flux longs : un ping toutes les 30 s détecte une connexion morte
		// (le control coupe un flux inactif après 120 s, api_contracts.streaming).
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 30 * time.Second, Timeout: 10 * time.Second, PermitWithoutStream: false}),
		grpc.WithChainUnaryInterceptor(unaryMetadata()),
		grpc.WithChainStreamInterceptor(streamMetadata()),
	)
	if err != nil {
		return nil, fmt.Errorf("bisonet: dial %s: %w", endpoint, err)
	}
	return &Client{Conn: conn, CloudSync: bisonetv2.NewCloudSyncServiceClient(conn),
		Admin: bisonetv2.NewAdminServiceClient(conn), Policy: bisonetv2.NewPolicyEngineServiceClient(conn),
		Network: bisonetv2.NewNetworkServiceClient(conn), Crypto: bisonetv2.NewCryptoServiceClient(conn), Certs: certs}, nil
}

// Close : ferme la connexion.
func (c *Client) Close() error {
	if c == nil || c.Conn == nil {
		return nil
	}
	return c.Conn.Close()
}

func transportCredentials(cfg configs.BisonetConfig, endpoint string) (credentials.TransportCredentials, *CertSource, error) {
	if cfg.Insecure {
		return insecure.NewCredentials(), nil, nil
	}
	if cfg.CertFile == "" || cfg.KeyFile == "" {
		return nil, nil, errors.New("bisonet: cert_file and key_file are required (mTLS)")
	}
	// ca_file vide : certificat du control signé par une autorité publique
	// (Let's Encrypt en production, ADR 0014 de Bisonet) : autorités du système.
	var pool *x509.CertPool
	if cfg.CAFile != "" {
		ca, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, nil, fmt.Errorf("bisonet: read ca_file: %w", err)
		}
		pool = x509.NewCertPool()
		if !pool.AppendCertsFromPEM(ca) {
			return nil, nil, errors.New("bisonet: ca_file holds no PEM certificate")
		}
	}
	certs, err := sharedCertSource(cfg.CertFile, cfg.KeyFile, strings.TrimSpace(cfg.RenewDir))
	if err != nil {
		return nil, nil, err
	}
	serverName := strings.TrimSpace(cfg.ServerName)
	if serverName == "" {
		host, _, err := net.SplitHostPort(endpoint)
		if err != nil {
			host = endpoint
		}
		serverName = host
	}
	return credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    pool,
		// Certificat relu à chaque poignée de main : un renouvellement
		// vaut pour les connexions suivantes, sans redémarrer.
		GetClientCertificate: certs.GetClientCertificate,
		ServerName:           serverName,
	}), certs, nil
}
