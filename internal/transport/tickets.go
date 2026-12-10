package transport

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"support-desk/internal/service"
)

func ticketList(tickets *service.Tickets, auth authHandlers, api bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		page, err := tickets.List(c.Request.Context(), c.GetInt64("user_id"), c.Query("status"), c.Query("page"))
		if errors.Is(err, service.ErrTicketUserNotFound) {
			auth.setCookie(c, "", -1)
			rejectLogin(c, api)
			return
		}
		if err != nil {
			ticketListError(c, err, api)
			return
		}
		if api {
			c.JSON(http.StatusOK, page)
			return
		}
		c.HTML(http.StatusOK, "tickets.html", gin.H{"List": page})
	}
}

func ticketListError(c *gin.Context, err error, api bool) {
	code, message := http.StatusServiceUnavailable, "Список заявок временно недоступен."
	if errors.Is(err, service.ErrInvalidTicketFilter) {
		code, message = http.StatusBadRequest, "Проверьте статус и номер страницы."
	} else {
		log.Printf("ticket list failed: %v", err)
	}
	if api {
		c.JSON(code, gin.H{"error": message})
		return
	}
	c.HTML(code, "tickets.html", gin.H{"Error": message})
}

func ticketDetail(tickets *service.Tickets, auth authHandlers, api bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		ticket, err := tickets.Get(c.Request.Context(), c.GetInt64("user_id"), c.Param("id"))
		if errors.Is(err, service.ErrTicketUserNotFound) {
			auth.setCookie(c, "", -1)
			rejectLogin(c, api)
			return
		}
		if err != nil {
			ticketDetailError(c, err, api)
			return
		}
		if api {
			c.JSON(http.StatusOK, ticket)
			return
		}
		c.HTML(http.StatusOK, "ticket.html", gin.H{"Ticket": ticket})
	}
}

func ticketDetailError(c *gin.Context, err error, api bool) {
	code, message := http.StatusServiceUnavailable, "Карточка заявки временно недоступна."
	switch {
	case errors.Is(err, service.ErrInvalidTicketID):
		code, message = http.StatusBadRequest, "Номер заявки должен быть положительным целым числом."
	case errors.Is(err, service.ErrTicketNotFound):
		code, message = http.StatusNotFound, "Заявка не найдена."
	case errors.Is(err, service.ErrInvalidTicketStatus):
		code, message = http.StatusUnprocessableEntity, "Неизвестный статус заявки."
	case errors.Is(err, service.ErrTicketStatusForbidden):
		code, message = http.StatusForbidden, "Менять статус может только сотрудник поддержки."
	case errors.Is(err, service.ErrTicketStatusConflict):
		code, message = http.StatusConflict, "Из текущего статуса этот переход недоступен."
	default:
		log.Printf("ticket detail failed: %v", err)
	}
	if api {
		c.JSON(code, gin.H{"error": message})
		return
	}
	c.HTML(code, "ticket.html", gin.H{"Error": message})
}

func addTicketComment(tickets *service.Tickets, auth authHandlers, api bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
		userID, ticketID := c.GetInt64("user_id"), c.Param("id")
		body, err := readCommentBody(c, api)
		if err != nil {
			code, message := http.StatusBadRequest, "Не удалось прочитать комментарий."
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				code, message = http.StatusRequestEntityTooLarge, "Слишком большой запрос."
			}
			commentFormError(c, tickets, auth, api, userID, ticketID, body, code, message)
			return
		}

		comment, err := tickets.AddComment(c.Request.Context(), userID, ticketID, body)
		switch {
		case errors.Is(err, service.ErrInvalidCommentBody):
			commentFormError(c, tickets, auth, api, userID, ticketID, body, http.StatusUnprocessableEntity,
				"Введите комментарий от 1 до 2 000 символов.")
		case errors.Is(err, service.ErrTicketUserNotFound):
			auth.setCookie(c, "", -1)
			rejectLogin(c, api)
		case err != nil:
			ticketDetailError(c, err, api)
		case api:
			c.JSON(http.StatusCreated, comment)
		default:
			c.Redirect(http.StatusSeeOther, "/tickets/"+ticketID+"#comments")
		}
	}
}

func readCommentBody(c *gin.Context, api bool) (string, error) {
	if !api {
		if err := c.Request.ParseForm(); err != nil {
			return "", err
		}
		return c.Request.PostForm.Get("body"), nil
	}

	var input struct {
		Body string `json:"body"`
	}
	err := decodeRequestObject(c.Request.Body, &input)
	return input.Body, err
}

func decodeRequestObject(body io.Reader, dst any) error {
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	err := decoder.Decode(new(json.RawMessage))
	if err == io.EOF {
		return nil
	}
	if err == nil {
		return errors.New("expected a single JSON object")
	}
	return err
}

func commentFormError(c *gin.Context, tickets *service.Tickets, auth authHandlers, api bool, userID int64, ticketID, body string, code int, message string) {
	if api {
		c.JSON(code, gin.H{"error": message})
		return
	}
	ticket, err := tickets.Get(c.Request.Context(), userID, ticketID)
	if errors.Is(err, service.ErrTicketUserNotFound) {
		auth.setCookie(c, "", -1)
		rejectLogin(c, false)
		return
	}
	if err != nil {
		ticketDetailError(c, err, false)
		return
	}
	c.HTML(code, "ticket.html", gin.H{"Ticket": ticket, "CommentError": message, "CommentBody": body})
}

func changeTicketStatus(tickets *service.Tickets, auth authHandlers, api bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4<<10)
		target, err := readTicketStatus(c, api)
		if err != nil {
			code, message := http.StatusBadRequest, "Не удалось прочитать новый статус."
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				code, message = http.StatusRequestEntityTooLarge, "Слишком большой запрос."
			}
			if api {
				c.JSON(code, gin.H{"error": message})
			} else {
				c.HTML(code, "ticket.html", gin.H{"Error": message})
			}
			return
		}

		result, err := tickets.ChangeStatus(c.Request.Context(), c.GetInt64("user_id"), c.Param("id"), target)
		switch {
		case errors.Is(err, service.ErrTicketUserNotFound):
			auth.setCookie(c, "", -1)
			rejectLogin(c, api)
		case err != nil:
			ticketDetailError(c, err, api)
		case api:
			c.JSON(http.StatusOK, result)
		default:
			c.Redirect(http.StatusSeeOther, "/tickets/"+c.Param("id"))
		}
	}
}

func readTicketStatus(c *gin.Context, api bool) (string, error) {
	if !api {
		if err := c.Request.ParseForm(); err != nil {
			return "", err
		}
		return c.Request.PostForm.Get("status"), nil
	}

	var input struct {
		Status string `json:"status"`
	}
	err := decodeRequestObject(c.Request.Body, &input)
	return input.Status, err
}

func newTicketPage(tickets *service.Tickets) gin.HandlerFunc {
	return func(c *gin.Context) {
		renderNewTicket(c, tickets, http.StatusOK, service.NewTicket{}, "")
	}
}

func createTicket(tickets *service.Tickets, auth authHandlers, api bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
		draft, err := readNewTicket(c, api)
		if err != nil {
			code, message := http.StatusBadRequest, "Не удалось прочитать данные заявки."
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				code, message = http.StatusRequestEntityTooLarge, "Слишком большой запрос."
			}
			newTicketError(c, tickets, api, code, draft, message)
			return
		}

		ticket, err := tickets.Create(c.Request.Context(), c.GetInt64("user_id"), draft)
		if errors.Is(err, service.ErrTicketUserNotFound) {
			auth.setCookie(c, "", -1)
			rejectLogin(c, api)
			return
		}
		if err != nil {
			code, message := newTicketErrorMessage(err)
			newTicketError(c, tickets, api, code, draft, message)
			return
		}

		id := strconv.FormatInt(ticket.ID, 10)
		if api {
			c.Header("Location", "/api/tickets/"+id)
			c.JSON(http.StatusCreated, ticket)
			return
		}
		c.Redirect(http.StatusSeeOther, "/tickets/"+id)
	}
}

func readNewTicket(c *gin.Context, api bool) (service.NewTicket, error) {
	var draft service.NewTicket
	if api {
		err := decodeRequestObject(c.Request.Body, &draft)
		return draft, err
	}
	if err := c.Request.ParseForm(); err != nil {
		return draft, err
	}
	categoryID, err := strconv.ParseInt(c.Request.PostForm.Get("category_id"), 10, 64)
	if err != nil {
		categoryID = 0
	}
	return service.NewTicket{
		Title: c.Request.PostForm.Get("title"), Body: c.Request.PostForm.Get("body"), CategoryID: categoryID,
	}, nil
}

func newTicketErrorMessage(err error) (int, string) {
	switch {
	case errors.Is(err, service.ErrInvalidTicketTitle):
		return http.StatusUnprocessableEntity, "Введите тему заявки."
	case errors.Is(err, service.ErrInvalidTicketBody):
		return http.StatusUnprocessableEntity, "Введите описание заявки."
	case errors.Is(err, service.ErrInvalidTicketCategory):
		return http.StatusUnprocessableEntity, "Выберите категорию из списка."
	default:
		log.Printf("ticket creation failed: %v", err)
		return http.StatusServiceUnavailable, "Создание заявки временно недоступно."
	}
}

func newTicketError(c *gin.Context, tickets *service.Tickets, api bool, code int, draft service.NewTicket, message string) {
	if api {
		c.JSON(code, gin.H{"error": message})
		return
	}
	renderNewTicket(c, tickets, code, draft, message)
}

func renderNewTicket(c *gin.Context, tickets *service.Tickets, code int, draft service.NewTicket, message string) {
	categories, err := tickets.ListCategories(c.Request.Context())
	if err != nil {
		log.Printf("list ticket categories failed: %v", err)
		c.HTML(http.StatusServiceUnavailable, "ticket_new.html", gin.H{
			"Draft": draft, "Error": "Не удалось загрузить категории. Попробуйте позже.", "CategoriesUnavailable": true,
		})
		return
	}
	c.HTML(code, "ticket_new.html", gin.H{"Draft": draft, "Categories": categories, "Error": message})
}
