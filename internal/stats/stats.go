package stats

//вспомогатгльный файл
import "time"

type Stats struct {
	Users            int
	OrdersTotal      int
	OrdersNew        int
	OrdersProcessing int
	OrdersInvalid    int
	OrdersProcessed  int
	TotalAccrual     float64
	TotalWithdrawn   float64
	GeneratedAt      time.Time
}
