// Пакет opcua содержит каркас клиента OPC UA и системы мониторинга среды (EMS).
// Политика безопасности: SignAndEncrypt, Basic256Sha256; порт 4840/TCP.
package opcua

import (
	"context"
	"time"
)

// SecurityPolicy — политика безопасности соединения OPC UA.
const SecurityPolicy = "http://opcfoundation.org/UA/SecurityPolicy#Basic256Sha256"

// Sample — значение технологического параметра (температура, влажность, перепад давления).
type Sample struct {
	NodeID   string
	Value    float64
	Unit     string
	Quality  string
	SourceTS time.Time
	ServerTS time.Time
}

// Client — интерфейс клиента OPC UA / EMS.
// Телеметрия буферизуется по политике Store-and-Forward; операции W&D блокируются при отклонениях.
type Client interface {
	Connect(ctx context.Context, endpoint string) error
	Read(ctx context.Context, nodeIDs ...string) ([]Sample, error)
	Subscribe(ctx context.Context, nodeIDs []string, out chan<- Sample) error
	Close() error
}
