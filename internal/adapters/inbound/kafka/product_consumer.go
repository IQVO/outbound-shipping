package kafka

import (
	"context"
	"log/slog"

	ce "github.com/cloudevents/sdk-go/v2/event"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/application/usecases"
)

// ProductTopic is product-master's integration topic.
const ProductTopic = "warehouse.product-master.events"

// The product-master types this service acts on, byte-identical to its
// AsyncAPI. Every other type on the topic is ignored.
const (
	TypeProductPackLevelDeclared = "com.warehouse.wms.product-master.product.ProductPackLevelDeclared"
	TypeProductPackLevelRetired  = "com.warehouse.wms.product-master.product.ProductPackLevelRetired"
	TypeProductStackingDeclared  = "com.warehouse.wms.product-master.product.ProductStackingDeclared"
	TypeProductClassified        = "com.warehouse.wms.product-master.product.ProductClassified"
)

// The payloads mirror product-master's events (restated here, never imported);
// fields this service does not use are ignored.

type productPackData struct {
	SKU     string `json:"sku"`
	Level   string `json:"level"`
	GTIN    string `json:"gtin"`
	Version int64  `json:"version"`
}

type productStackingData struct {
	SKU           string `json:"sku"`
	Level         string `json:"level"`
	Orientation   string `json:"orientation"`
	MaxLoadOnTopG int    `json:"max_load_on_top_g"`
	Version       int64  `json:"version"`
}

type productClassifiedData struct {
	SKU              string   `json:"sku"`
	HandlingTags     []string `json:"handling_tags"`
	TemperatureClass string   `json:"temperature_class"`
	DOTHazardClass   int      `json:"dot_hazard_class"`
	Version          int64    `json:"version"`
}

// ProductUseCases is the use case the product consumer dispatches to.
type ProductUseCases struct {
	Apply *usecases.ApplyProductFacts
}

// ProductHandlers maps the product topic's consumed types to their use case.
func ProductHandlers(uc ProductUseCases, logger *slog.Logger) map[string]HandlerFunc {
	logger = defaultLogger(logger)
	return map[string]HandlerFunc{
		TypeProductPackLevelDeclared: packHandler(uc, logger, false),
		TypeProductPackLevelRetired:  packHandler(uc, logger, true),
		TypeProductStackingDeclared: func(ctx context.Context, e ce.Event) error {
			d, err := decodeData[productStackingData](e)
			if err != nil {
				return err
			}
			return apply(ctx, logger, e, func() (usecases.Outcome, error) {
				return uc.Apply.HandleStacking(ctx, e.ID(), repository.Stacking{
					SKU: d.SKU, Level: d.Level, Orientation: d.Orientation,
					MaxLoadOnTopG: d.MaxLoadOnTopG, Version: d.Version,
				})
			})
		},
		TypeProductClassified: func(ctx context.Context, e ce.Event) error {
			d, err := decodeData[productClassifiedData](e)
			if err != nil {
				return err
			}
			return apply(ctx, logger, e, func() (usecases.Outcome, error) {
				return uc.Apply.HandleClassification(ctx, e.ID(), repository.Classification{
					SKU: d.SKU, HandlingTags: d.HandlingTags, TemperatureClass: d.TemperatureClass,
					DOTHazardClass: d.DOTHazardClass, Version: d.Version,
				})
			})
		},
	}
}

func packHandler(uc ProductUseCases, logger *slog.Logger, retired bool) HandlerFunc {
	return func(ctx context.Context, e ce.Event) error {
		d, err := decodeData[productPackData](e)
		if err != nil {
			return err
		}
		return apply(ctx, logger, e, func() (usecases.Outcome, error) {
			return uc.Apply.HandlePack(ctx, e.ID(), repository.PackRef{
				SKU: d.SKU, Level: d.Level, GTIN: d.GTIN, Version: d.Version, Retired: retired,
			})
		})
	}
}

// NewProductConsumer reads product-master's topic under groupID
// (PRODUCT_CONSUMER_GROUP, never a literal). A new group starts at the first
// offset, so the local copy is built from the retained history.
func NewProductConsumer(brokers []string, groupID string, uc ProductUseCases, logger *slog.Logger) *Consumer {
	return NewProductConsumerForTopic(brokers, ProductTopic, groupID, uc, logger)
}

// NewProductConsumerForTopic is NewProductConsumer on an explicit topic.
func NewProductConsumerForTopic(brokers []string, topic, groupID string, uc ProductUseCases, logger *slog.Logger) *Consumer {
	return newConsumer("product consumer", brokers, topic, groupID, ProductHandlers(uc, logger), logger)
}
