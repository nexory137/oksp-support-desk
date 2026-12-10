package transport

import (
	"embed"
	"html/template"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"

	"support-desk/internal/service"
)

//go:embed templates/*.html
var pagesFS embed.FS

func NewRouter(readiness *service.Readiness, auth *service.Auth, tickets *service.Tickets, secureCookie bool) (*gin.Engine, error) {
	pages, err := template.ParseFS(pagesFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	router := gin.New()
	router.RedirectTrailingSlash = false
	router.GET("/healthz", func(c *gin.Context) {
		if err := readiness.Check(c.Request.Context()); err != nil {
			log.Printf("PostgreSQL readiness check failed: %v", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	router.SetHTMLTemplate(pages)
	handlers := authHandlers{auth: auth, secureCookie: secureCookie}
	origin := http.NewCrossOriginProtection()
	checkOrigin := func(c *gin.Context) {
		if err := origin.Check(c.Request); err != nil {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
	}
	router.GET("/login", handlers.loginPage)
	router.POST("/login", checkOrigin, handlers.login)

	web := router.Group("/", handlers.requireLogin(false))
	web.GET("/", ticketList(tickets, handlers, false))
	web.GET("/summary", ticketSummary(tickets, false))
	web.GET("/tickets/new", newTicketPage(tickets))
	web.GET("/tickets/:id", ticketDetail(tickets, handlers, false))
	web.POST("/tickets", checkOrigin, createTicket(tickets, handlers, false))
	web.POST("/tickets/:id/comments", checkOrigin, addTicketComment(tickets, handlers, false))
	web.POST("/tickets/:id/status", checkOrigin, changeTicketStatus(tickets, handlers, false))
	web.POST("/logout", checkOrigin, handlers.logout)

	api := router.Group("/api", handlers.requireLogin(true))
	api.GET("/tickets", ticketList(tickets, handlers, true))
	api.GET("/summary", ticketSummary(tickets, true))
	api.POST("/tickets", checkOrigin, createTicket(tickets, handlers, true))
	api.GET("/tickets/:id", ticketDetail(tickets, handlers, true))
	api.POST("/tickets/:id/comments", checkOrigin, addTicketComment(tickets, handlers, true))
	api.PATCH("/tickets/:id/status", checkOrigin, changeTicketStatus(tickets, handlers, true))
	return router, nil
}
