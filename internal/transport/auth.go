package transport

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"support-desk/internal/service"
)

const authCookie = "support_desk_session"

type authHandlers struct {
	auth         *service.Auth
	secureCookie bool
}

func (h authHandlers) loginPage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.HTML(http.StatusOK, "login.html", nil)
}

func (h authHandlers) login(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if err := c.Request.ParseForm(); err != nil {
		c.HTML(http.StatusBadRequest, "login.html", gin.H{"Error": "Не удалось прочитать форму."})
		return
	}

	login := strings.TrimSpace(c.Request.PostForm.Get("login"))
	password := c.Request.PostForm.Get("password")
	token, err := h.auth.Login(c.Request.Context(), login, password)
	if errors.Is(err, service.ErrInvalidCredentials) {
		c.HTML(http.StatusUnauthorized, "login.html", gin.H{"Error": "Неверный логин или пароль.", "Login": login})
		return
	}
	if err != nil {
		log.Printf("login failed: %v", err)
		c.HTML(http.StatusServiceUnavailable, "login.html", gin.H{"Error": "Вход временно недоступен."})
		return
	}
	h.setCookie(c, token, int(service.LoginTTL.Seconds()))
	c.Redirect(http.StatusSeeOther, "/")
}

func (h authHandlers) requireLogin(api bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		token, err := c.Cookie(authCookie)
		if err == nil {
			userID, err := h.auth.UserIDFromToken(token)
			if err == nil {
				c.Set("user_id", userID)
				c.Next()
				return
			}
			h.setCookie(c, "", -1)
		}
		rejectLogin(c, api)
	}
}

func rejectLogin(c *gin.Context, api bool) {
	c.Abort()
	if api {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
		return
	}
	c.Redirect(http.StatusSeeOther, "/login")
}

func (h authHandlers) logout(c *gin.Context) {
	h.setCookie(c, "", -1)
	c.Redirect(http.StatusSeeOther, "/login")
}

func (h authHandlers) setCookie(c *gin.Context, value string, maxAge int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     authCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.secureCookie,
		SameSite: http.SameSiteLaxMode,
	})
}
