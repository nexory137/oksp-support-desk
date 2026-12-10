package transport

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"

	"support-desk/internal/service"
)

func ticketSummary(tickets *service.Tickets, api bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		summary, err := tickets.Summary(c.Request.Context())
		if err != nil {
			log.Printf("ticket summary failed: %v", err)
			const message = "Сводка временно недоступна."
			if api {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": message})
			} else {
				c.HTML(http.StatusServiceUnavailable, "summary.html", gin.H{"Error": message})
			}
			return
		}
		if api {
			c.JSON(http.StatusOK, summary)
			return
		}
		c.HTML(http.StatusOK, "summary.html", gin.H{"Summary": summary})
	}
}
