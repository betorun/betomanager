package domain

import (
	"errors"

	"k8s.io/apimachinery/pkg/api/resource"
)

// Ressources des objets qui accompagnent le site, comptées dans le quota du
// projet comme tout conteneur. La base PostgreSQL gérée (CloudNativePG)
// n'est pas un conteneur du projet : elle n'y compte pas.
const (
	// CompanionCPULimit / CompanionMemory : service du catalogue en taille
	// « mini » (MariaDB, Valkey) ; vérifié contre le catalogue des services.
	CompanionCPULimit = "250m"
	CompanionMemory   = "256Mi"
	// CronCPURequest / CronCPULimit / CronMemory : tâche planifiée (curl).
	CronCPURequest = "20m"
	CronCPULimit   = "200m"
	CronMemory     = "64Mi"
)

var (
	ErrNoCPU     = errors.New("the project does not have enough CPU left for this application: choose a smaller size, raise the project quota or use another project")
	ErrNoMemory  = errors.New("the project does not have enough memory left for this application: choose a smaller size, raise the project quota or use another project")
	ErrNoStorage = errors.New("the project does not have enough storage left for this application: choose a smaller disk, raise the project quota or use another project")
)

// Footprint : ressources comptées dans le quota du projet (limites).
type Footprint struct {
	CPUm      int64 `json:"cpu_m"`
	MemoryMi  int64 `json:"memory_mi"`
	StorageMi int64 `json:"storage_mi"`
}

// Fits : f tient dans room ; sinon l'erreur de la première ressource manquante.
func (f Footprint) Fits(room Footprint) error {
	switch {
	case f.CPUm > room.CPUm:
		return ErrNoCPU
	case f.MemoryMi > room.MemoryMi:
		return ErrNoMemory
	case f.StorageMi > room.StorageMi:
		return ErrNoStorage
	}
	return nil
}

// Footprint : ce que l'application compte dans le quota, pour une taille et
// un disque de fichiers donnés.
func (t Template) Footprint(size Size, disk string) Footprint {
	f := Footprint{CPUm: MilliCPU(size.CPULimit), MemoryMi: Mebi(size.Memory), StorageMi: Mebi(disk)}
	companion := func(d string) {
		f.CPUm += MilliCPU(CompanionCPULimit)
		f.MemoryMi += Mebi(CompanionMemory)
		f.StorageMi += Mebi(d)
	}
	if t.Database.Template != "" && !t.Database.Managed() {
		companion(t.Database.Disk)
	}
	if t.Cache != nil {
		companion(t.Cache.Disk)
	}
	if t.CronSchedule != "" {
		f.CPUm += MilliCPU(CronCPULimit)
		f.MemoryMi += Mebi(CronMemory)
	}
	return f
}

// WithNeeds : copie du modèle dont chaque taille porte son besoin total
// (site et compagnons, hors disque des fichiers), pour la console.
func (t Template) WithNeeds() Template {
	sizes := make([]Size, len(t.Sizes))
	for i, s := range t.Sizes {
		f := t.Footprint(s, "")
		s.Need = &f
		sizes[i] = s
	}
	t.Sizes = sizes
	return t
}

// MilliCPU : « 1500m », « 2 » → millièmes de CPU (0 si illisible).
func MilliCPU(q string) int64 {
	v, err := resource.ParseQuantity(q)
	if err != nil {
		return 0
	}
	return v.MilliValue()
}

// Mebi : « 1536Mi », « 2Gi » → Mi (0 si vide ou illisible).
func Mebi(q string) int64 {
	if q == "" {
		return 0
	}
	v, err := resource.ParseQuantity(q)
	if err != nil {
		return 0
	}
	return v.Value() / (1 << 20)
}
