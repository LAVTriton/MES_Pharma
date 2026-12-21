// Пакет recipes — модуль управления рецептурами MBR по ISA-88.
package recipes

import "context"

// Lifecycle — статус версии рецептуры.
type Lifecycle string

const (
	Draft     Lifecycle = "DRAFT"
	InReview  Lifecycle = "REVIEW"
	Approved  Lifecycle = "APPROVED"
	Effective Lifecycle = "EFFECTIVE"
	Retired   Lifecycle = "RETIRED"
)

// Ingredient — позиция рецептуры с допусками навески.
type Ingredient struct {
	MaterialID      string
	TargetQty       float64
	MinQty          float64
	MaxQty          float64
	Unit            string
	PotencyAdjusted bool
}

// MasterRecipe — версия мастер-рецептуры (MBR).
type MasterRecipe struct {
	ID          string
	Version     int
	Status      Lifecycle
	DosageForm  string // SOLID / LIQUID
	Ingredients []Ingredient
}

// Repository — хранилище рецептур.
type Repository interface {
	GetEffective(ctx context.Context, productID string) (MasterRecipe, error)
}
