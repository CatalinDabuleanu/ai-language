package done

import (
	"errors"
	"fmt"
	"strconv"

	"app/internal/command"
)

// Feature marks tasks as done.
type Feature struct{ deps Deps }

func New(deps Deps) (*Feature, error) { return &Feature{deps: deps}, nil }

func (f *Feature) Commands() []command.Command {
	return []command.Command{{Name: "done", Usage: "<number>", Summary: "Tick a task", Run: f.done}}
}

func (f *Feature) done(io command.IO, args []string) error {
	if len(args) != 1 {
		return errors.New("say which task is done, such as: todo done 1")
	}
	number, err := strconv.Atoi(args[0])
	if err != nil {
		return fmt.Errorf("%q is not a task number", args[0])
	}
	tasks, err := f.deps.Tasks.Load()
	if err != nil {
		return err
	}
	for i := range tasks {
		if tasks[i].Number == number {
			tasks[i].Done = true
			if err := f.deps.Tasks.Save(tasks); err != nil {
				return err
			}
			fmt.Fprintln(io.Out, "Done:", tasks[i].Text)
			return nil
		}
	}
	return fmt.Errorf("there is no task %d", number)
}
