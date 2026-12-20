package tasks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"app/internal/command"
)

const file = "todo.json"

// Task is one thing to do.
type Task struct {
	Number int    `json:"number"`
	Text   string `json:"text"`
	Done   bool   `json:"done"`
}

// Feature adds and lists tasks.
type Feature struct{}

func New(deps Deps) (*Feature, error) { return &Feature{}, nil }

func (f *Feature) Commands() []command.Command {
	return []command.Command{
		{Name: "add", Usage: "<text>", Summary: "Add a task", Run: f.add},
		{Name: "list", Summary: "Show all tasks", Run: f.list},
	}
}

func (f *Feature) add(io command.IO, args []string) error {
	text := strings.TrimSpace(strings.Join(args, " "))
	if text == "" {
		return errors.New("say what to do, such as: todo add Buy milk")
	}
	tasks, err := f.Load()
	if err != nil {
		return err
	}
	number := 1
	if len(tasks) > 0 {
		number = tasks[len(tasks)-1].Number + 1
	}
	if err := f.Save(append(tasks, Task{Number: number, Text: text})); err != nil {
		return err
	}
	fmt.Fprintf(io.Out, "Added %d: %s\n", number, text)
	return nil
}

func (f *Feature) list(io command.IO, args []string) error {
	tasks, err := f.Load()
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		fmt.Fprintln(io.Out, "Nothing to do.")
	}
	for _, task := range tasks {
		box := " "
		if task.Done {
			box = "x"
		}
		fmt.Fprintf(io.Out, "%d. [%s] %s\n", task.Number, box, task.Text)
	}
	return nil
}

// Load returns all tasks, oldest first.
func (f *Feature) Load() ([]Task, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tasks []Task
	if err := json.Unmarshal(data, &tasks); err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	return tasks, nil
}

// Save replaces all tasks.
func (f *Feature) Save(tasks []Task) error {
	data, err := json.Marshal(tasks)
	if err != nil {
		return err
	}
	return os.WriteFile(file, data, 0o600)
}
