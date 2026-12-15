package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/katbyte/home-assistant-mcp/sdk/homeassistant"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The to-do lists, as the app's To-do lists page has them: the shopping list, and any an integration keeps, with their items added, ticked
// off, changed, moved and removed.

// What a to-do list says it can do with its items, as the bits of its supported_features, with the words todo_list says them in.
var todoCan = []struct {
	bit  int
	word string
}{{1, "add"}, {2, "remove"}, {4, "change"}, {8, "move"}, {16, "due dates"}, {32, "due times"}, {64, "descriptions"}}

const (
	todoAdds        = 1
	todoRemoves     = 2
	todoChanges     = 4
	todoMoves       = 8
	todoDueDates    = 16
	todoDueTimes    = 32
	todoDescription = 64
)

// todoList is a to-do list as the to-do tools list it.
type todoList struct {
	List homeassistant.EntityID `json:"list"          jsonschema:"its entity_id, which the other todo tools take beside its name"`
	Name string                 `json:"name"`
	Open int                    `json:"open"          jsonschema:"items not yet done"`
	Can  []string               `json:"can,omitempty" jsonschema:"what it lets be done to its items: add, remove, change, move, and give due dates, due times and descriptions"`
	bits int
}

func todoListID(l *todoList) string   { return string(l.List) }
func todoListName(l *todoList) string { return l.Name }

// todoItem is one item of a to-do list, as the to-do tools answer it.
type todoItem struct {
	Place       int    `json:"place"                 jsonschema:"where it is in the list, counting from 1"`
	Item        string `json:"item"                  jsonschema:"its uid, which the item tools take beside its summary"`
	Summary     string `json:"summary"`
	Done        bool   `json:"done"`
	Due         string `json:"due,omitempty"         jsonschema:"a date, or a date and time"`
	Description string `json:"description,omitempty"`
}

func todoItemID(i *todoItem) string   { return i.Item }
func todoItemName(i *todoItem) string { return i.Summary }

// todoLists is every to-do list, by name.
func (r *registry) todoLists(ctx context.Context) ([]todoList, error) {
	states, err := r.ha.Core.GetStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading the states: %w", err)
	}
	var lists []todoList
	for i := range states.Answer {
		s := &states.Answer[i]
		if domainOf(s.EntityId) != "todo" {
			continue
		}
		l := todoList{List: s.EntityId, Name: text(s.Attributes["friendly_name"]), bits: features(s)}
		_, _ = fmt.Sscan(s.State, &l.Open)
		for _, c := range todoCan {
			if l.bits&c.bit != 0 {
				l.Can = append(l.Can, c.word)
			}
		}
		lists = append(lists, l)
	}
	slices.SortFunc(lists, func(a, b todoList) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })

	return lists, nil
}

// todoListAsked is the list asked for, by entity_id or name, which has to let what is asked be done.
func (r *registry) todoListAsked(ctx context.Context, asked string, needs int, doing string) (*todoList, error) {
	lists, err := r.todoLists(ctx)
	if err != nil {
		return nil, err
	}
	l, err := pick("to-do list", "todo_list", lists, asked, todoListID, todoListName)
	if err != nil {
		return nil, err
	}
	if needs != 0 && l.bits&needs == 0 {
		return nil, fmt.Errorf("the to-do list %s does not let items be %s", l.Name, doing)
	}

	return l, nil
}

// todoItems is the items of a list, in its order.
func (r *registry) todoItems(ctx context.Context, list homeassistant.EntityID) ([]todoItem, error) {
	got, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "todo", Service: "get_items", Target: &homeassistant.FieldsTarget{EntityId: list}, ReturnResponse: new(true)})
	if err != nil {
		return nil, fmt.Errorf("reading the items of %s: %w", list, err)
	}
	items, times := []todoItem{}, r.clock(ctx)
	if got.Answer == nil {
		return items, nil
	}
	for i, raw := range anyList(anyRecord(anyRecord(got.Answer.Response)[string(list)])["items"]) {
		item := anyRecord(raw)
		items = append(items, todoItem{Place: i + 1, Item: text(item["uid"]), Summary: text(item["summary"]), Done: item["status"] == "completed", Due: times.told(text(item["due"])), Description: text(item["description"])})
	}

	return items, nil
}

// todoChanged is what a tool that changes a list's items answers.
type todoChanged struct {
	Changed bool       `json:"changed" jsonschema:"something was changed; with a dry run, something would be"`
	Changes []string   `json:"changes"`
	Items   []todoItem `json:"items"   jsonschema:"the list's items read back afterwards; with a dry run, as they are now"`
	undoOut
}

// todoDue is the field an item's due date or time is sent in, the bit a list needs to take it, and what it is called: a date alone is a due
// date.
func todoDue(due string) (field string, needs int, called string) {
	if len(due) == len("2006-01-02") {
		return "due_date", todoDueDates, "due dates"
	}

	return "due_datetime", todoDueTimes, "due times"
}

func registerTodoTools(r *registry) {
	type listIn struct {
		Query string `json:"query,omitempty" jsonschema:"only lists whose name or entity_id has this"`
	}
	type listOut struct {
		Lists []todoList `json:"lists"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "todo_list",
		Description: "List the to-do lists, as the app's To-do lists page does: each one's name, how many items are not yet done, and what it lets be done to its items.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
		lists, err := r.todoLists(ctx)
		if err != nil {
			return nil, listOut{}, err
		}
		out := listOut{Lists: []todoList{}}
		for _, l := range lists {
			if has(in.Query, l.Name, string(l.List)) {
				out.Lists = append(out.Lists, l)
			}
		}

		return nil, out, nil
	})

	type getIn struct {
		List   string `json:"list"             jsonschema:"the to-do list, by entity_id or name"`
		Status string `json:"status,omitempty" jsonschema:"open for the items not yet done, done for the ones done; both unless given"`
	}
	type getOut struct {
		List  todoList   `json:"list"`
		Items []todoItem `json:"items" jsonschema:"in the list's order"`
	}
	add(r, readTool, &mcp.Tool{
		Name:        "todo_get",
		Description: "Read a to-do list's items in order, as its page does: each one's summary, whether it is done, when it is due and its description.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
		if in.Status != "" && in.Status != "open" && in.Status != "done" {
			return nil, getOut{}, fmt.Errorf("status is open or done, not %s", in.Status)
		}
		l, err := r.todoListAsked(ctx, in.List, 0, "")
		if err != nil {
			return nil, getOut{}, err
		}
		items, err := r.todoItems(ctx, l.List)
		if err != nil {
			return nil, getOut{}, err
		}
		out := getOut{List: *l, Items: []todoItem{}}
		for _, item := range items {
			if in.Status == "" || item.Done == (in.Status == "done") {
				out.Items = append(out.Items, item)
			}
		}

		return nil, out, nil
	})

	type addIn struct {
		List        string `json:"list"                  jsonschema:"the to-do list, by entity_id or name"`
		Summary     string `json:"summary"               jsonschema:"what the item says"`
		Due         string `json:"due,omitempty"         jsonschema:"when it is due: a date as 2026-12-24, or a date and time as 2026-12-24T18:00:00"`
		Description string `json:"description,omitempty"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "todo_item_add",
		Description: "Add an item to the end of a to-do list, as its Add item box does, with when it is due and a description where the list takes them. Answers the items read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in addIn) (*mcp.CallToolResult, todoChanged, error) {
		if strings.TrimSpace(in.Summary) == "" {
			return nil, todoChanged{}, errors.New("an item needs a summary")
		}
		l, err := r.todoListAsked(ctx, in.List, todoAdds, "added")
		if err != nil {
			return nil, todoChanged{}, err
		}
		data := map[string]any{"item": in.Summary}
		if in.Due != "" {
			field, needs, called := todoDue(in.Due)
			if l.bits&needs == 0 {
				return nil, todoChanged{}, fmt.Errorf("the to-do list %s does not take %s", l.Name, called)
			}
			data[field] = r.clock(ctx).sent(in.Due)
		}
		if in.Description != "" {
			if l.bits&todoDescription == 0 {
				return nil, todoChanged{}, fmt.Errorf("the to-do list %s does not take descriptions", l.Name)
			}
			data["description"] = in.Description
		}

		return r.changeTodo(ctx, l, in.DryRun, func(done *changes, _ []todoItem) error {
			if done.did("added %q to %s", in.Summary, l.Name) {
				return r.todoCall(ctx, l, "add_item", data)
			}

			return nil
		})
	})

	type updateIn struct {
		List        string  `json:"list"                  jsonschema:"the to-do list, by entity_id or name"`
		Item        string  `json:"item"                  jsonschema:"the item, by its uid or summary"`
		Summary     string  `json:"summary,omitempty"     jsonschema:"what it says, to rename it"`
		Done        *bool   `json:"done,omitempty"        jsonschema:"tick it off, or put it back as not done"`
		Due         *string `json:"due,omitempty"         jsonschema:"when it is due: a date, or a date and time; none to clear it"`
		Description *string `json:"description,omitempty" jsonschema:"its description; empty to clear it"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "todo_item_update",
		Description: "Change an item of a to-do list, as its dialog does: rename it, tick it off or put it back, or change when it is due or its description. The rest is kept. Answers the items read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, todoChanged, error) {
		l, err := r.todoListAsked(ctx, in.List, todoChanges, "changed")
		if err != nil {
			return nil, todoChanged{}, err
		}

		return r.changeTodo(ctx, l, in.DryRun, func(done *changes, items []todoItem) error {
			item, err := pick("item", "todo_get", items, in.Item, todoItemID, todoItemName)
			if err != nil {
				return err
			}
			data, said := map[string]any{"item": item.Item}, []string{}
			if in.Summary != "" && in.Summary != item.Summary {
				data["rename"], said = in.Summary, append(said, fmt.Sprintf("renamed it %q", in.Summary))
			}
			if in.Done != nil && *in.Done != item.Done {
				data["status"], said = "needs_action", append(said, "put it back as not done")
				if *in.Done {
					data["status"], said[len(said)-1] = "completed", "ticked it off"
				}
			}
			if in.Due != nil && !sameMoment(*in.Due, item.Due) && (*in.Due != "none" || item.Due != "") {
				field, needs, called := todoDue(cmpNone(*in.Due, item.Due))
				switch {
				case l.bits&needs == 0:
					return fmt.Errorf("the to-do list %s does not take %s", l.Name, called)
				case *in.Due == "none":
					data[field], said = nil, append(said, "cleared when it is due")
				default:
					data[field], said = r.clock(ctx).sent(*in.Due), append(said, "set it due "+*in.Due)
				}
			}
			if in.Description != nil && *in.Description != item.Description {
				if l.bits&todoDescription == 0 {
					return fmt.Errorf("the to-do list %s does not take descriptions", l.Name)
				}
				data["description"], said = *in.Description, append(said, "changed its description")
				if *in.Description == "" {
					data["description"], said[len(said)-1] = nil, "cleared its description"
				}
			}
			if len(said) > 0 && done.did("changed %q on %s: %s", item.Summary, l.Name, joined(said)) {
				return r.todoCall(ctx, l, "update_item", data)
			}

			return nil
		})
	})

	type moveIn struct {
		List     string `json:"list"     jsonschema:"the to-do list, by entity_id or name"`
		Item     string `json:"item"     jsonschema:"the item, by its uid or summary"`
		Position int    `json:"position" jsonschema:"where to put it, counting from 1"`
		dryRunIn
	}
	add(r, writeTool, &mcp.Tool{
		Name:        "todo_item_move",
		Description: "Move an item of a to-do list to another place in it, as dragging it does. Answers the items read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in moveIn) (*mcp.CallToolResult, todoChanged, error) {
		l, err := r.todoListAsked(ctx, in.List, todoMoves, "moved")
		if err != nil {
			return nil, todoChanged{}, err
		}

		return r.changeTodo(ctx, l, in.DryRun, func(done *changes, items []todoItem) error {
			item, err := pick("item", "todo_get", items, in.Item, todoItemID, todoItemName)
			if err != nil {
				return err
			}
			if in.Position < 1 || in.Position > len(items) {
				return fmt.Errorf("the item can go from place 1 to %d of %s", len(items), l.Name)
			}
			if in.Position == item.Place {
				return nil
			}
			rest := slices.DeleteFunc(slices.Clone(items), func(i todoItem) bool { return i.Item == item.Item })
			after := ""
			if in.Position > 1 {
				after = rest[in.Position-2].Item
			}
			if done.did("moved %q to place %d of %s", item.Summary, in.Position, l.Name) {
				if _, err := r.ha.TodoItem.Move(ctx, homeassistant.TodoItemMoveFields{EntityId: l.List, Uid: item.Item, PreviousUid: after}); err != nil {
					return fmt.Errorf("moving %q: %w", item.Summary, err)
				}
			}

			return nil
		})
	})

	type removeIn struct {
		List  string   `json:"list"            jsonschema:"the to-do list, by entity_id or name"`
		Items []string `json:"items,omitempty" jsonschema:"the items to remove, by uid or summary"`
		Done  bool     `json:"done,omitempty"  jsonschema:"remove every item that is done, as Clear checked items does"`
		dryRunIn
	}
	add(r, deleteTool, &mcp.Tool{
		Name:        "todo_item_remove",
		Description: "Remove items from a to-do list, or every item that is done. Answers the items read back.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in removeIn) (*mcp.CallToolResult, todoChanged, error) {
		if len(in.Items) == 0 && !in.Done {
			return nil, todoChanged{}, errors.New("name the items to remove, or ask for the ones done")
		}
		l, err := r.todoListAsked(ctx, in.List, todoRemoves, "removed")
		if err != nil {
			return nil, todoChanged{}, err
		}

		return r.changeTodo(ctx, l, in.DryRun, func(done *changes, items []todoItem) error {
			gone := []string{}
			if len(in.Items) > 0 {
				found, err := picks("item", "todo_get", items, in.Items, todoItemID, todoItemName)
				if err != nil {
					return err
				}
				for _, item := range found {
					done.did("removed %q from %s", item.Summary, l.Name)
					gone = append(gone, item.Item)
				}
			}
			if in.Done {
				for _, item := range items {
					if item.Done && !slices.Contains(gone, item.Item) {
						done.did("removed %q from %s, which was done", item.Summary, l.Name)
						gone = append(gone, item.Item)
					}
				}
			}
			if len(gone) > 0 && !done.dry {
				return r.todoCall(ctx, l, "remove_item", map[string]any{"item": gone})
			}

			return nil
		})
	})
}

// changeTodo reads a list's items, has change say and make its change, and answers the items read back.
func (r *registry) changeTodo(ctx context.Context, l *todoList, dry bool, change func(done *changes, items []todoItem) error) (*mcp.CallToolResult, todoChanged, error) {
	items, err := r.todoItems(ctx, l.List)
	if err != nil {
		return nil, todoChanged{}, err
	}
	out := todoChanged{Items: items}
	done := &changes{dry: dry}
	if !dry {
		if err := r.keep(ctx, "todo", string(l.List), string(l.List)); err != nil {
			return nil, out, err
		}
	}
	if err := change(done, items); err != nil {
		return nil, out, err
	}
	if len(done.said) > 0 && !dry {
		if out.Items, err = r.todoItems(ctx, l.List); err != nil {
			return nil, out, err
		}
	}
	out.Changed, out.Changes = len(done.said) > 0, done.list()

	return nil, out, nil
}

// todoCall runs a to-do action on a list.
func (r *registry) todoCall(ctx context.Context, l *todoList, action string, data map[string]any) error {
	if _, err := r.ha.Core.CallService(ctx, homeassistant.CallServiceFields{Domain: "todo", Service: action, ServiceData: data, Target: &homeassistant.FieldsTarget{EntityId: l.List}}); err != nil {
		return fmt.Errorf("changing %s: %w", l.Name, err)
	}

	return nil
}

// cmpNone is asked, or had when asked is none: the due date or time an item is cleared of, so the right one is cleared.
func cmpNone(asked, had string) string {
	if asked == "none" {
		return had
	}

	return asked
}
