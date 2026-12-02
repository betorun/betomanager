package security

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Ressources du plan exploitant (ADR 0021 §2). Une route d'exploitation vise
// la ressource la plus précise : une liaison posée sur une région ou un
// cluster y suffit, une liaison sur platform vaut partout.

// ClusterResource : cluster du paramètre d'URL name (platform/clusters/{id}).
func ClusterResource(name string) ResourceResolver {
	return func(c *gin.Context) (iam.ResourceName, error) {
		id := strings.TrimSpace(c.Param(name))
		if !iam.ValidOperatorSegment(id) {
			return "", ErrResourceRefInvalid
		}
		return iam.ClusterName(id), nil
	}
}

// RegionResource : région du catalogue dans le paramètre d'URL name.
func RegionResource(name string) ResourceResolver {
	return func(c *gin.Context) (iam.ResourceName, error) {
		code := strings.TrimSpace(c.Param(name))
		if !iam.ValidOperatorSegment(code) {
			return "", ErrResourceRefInvalid
		}
		return iam.RegionName(code), nil
	}
}

// ClusterUnlessMoved : le cluster du paramètre name, ou platform si le corps
// JSON change le champ field (sa région). Déplacer un cluster d'une région à
// une autre change qui le gouverne : c'est une décision de niveau platform.
func ClusterUnlessMoved(name, field string) ResourceResolver {
	cluster := ClusterResource(name)
	return func(c *gin.Context) (iam.ResourceName, error) {
		r, err := cluster(c)
		if err != nil {
			return "", err
		}
		payload, err := peekJSONObject(c)
		if err != nil {
			return "", err
		}
		if raw, ok := payload[field]; ok && string(raw) != "null" {
			return iam.Platform, nil
		}
		return r, nil
	}
}

// RegionInBody : région du champ field du corps JSON (déclarer un cluster
// dans une région) ; platform si le champ est vide ou illisible, ce qui
// demande plus, jamais moins.
func RegionInBody(field string) ResourceResolver {
	return func(c *gin.Context) (iam.ResourceName, error) {
		payload, err := peekJSONObject(c)
		if err != nil {
			return "", err
		}
		var code string
		if json.Unmarshal(payload[field], &code) != nil {
			return iam.Platform, nil
		}
		if code = strings.TrimSpace(code); !iam.ValidOperatorSegment(code) {
			return iam.Platform, nil
		}
		return iam.RegionName(code), nil
	}
}

// peekJSONObject : corps JSON (objet) remis en place pour le handler.
func peekJSONObject(c *gin.Context) (map[string]json.RawMessage, error) {
	if c.Request.Body == nil {
		return nil, ErrResourceRefInvalid
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxPeekBody+1))
	if err != nil || len(body) > maxPeekBody {
		return nil, ErrResourceRefInvalid
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, ErrResourceRefInvalid
	}
	return payload, nil
}
