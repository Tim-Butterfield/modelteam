package modelteam_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/Tim-Butterfield/modelcall"
	"github.com/Tim-Butterfield/modelcall/modelcalltest"
	"github.com/Tim-Butterfield/modelteam"
)

// scripted returns a fake adapter that answers its calls with replies, in order. A real team uses
// adapters from modelcall's shell or httpapi packages instead.
func scripted(name string, replies ...modelcalltest.Response) *modelcalltest.Adapter {
	n := 0
	return &modelcalltest.Adapter{AdapterName: name, Respond: func(context.Context, modelcall.Call) (modelcalltest.Response, error) {
		r := replies[n]
		n++
		return r, nil
	}}
}

func say(s string) modelcalltest.Response { return modelcalltest.Response{Stdout: []byte(s)} }

func failed() modelcalltest.Response { return modelcalltest.Response{ExitCode: 1} }

func steps(calls []modelteam.CallRecord) string {
	var s []string
	for _, c := range calls {
		s = append(s, c.Info.String())
	}
	return strings.Join(s, "\n")
}

// A worker's first attempt is rejected; its second, made with the lead's feedback, is accepted.
func ExampleTeam_Run() {
	worker := scripted("worker",
		say("Go is fast\nand simple"),
		say("Gophers write clean code\nchannels carry messages\nsimple and fast builds"))
	lead := scripted("lead",
		say(`{"accept": false, "feedback": "A haiku has three lines."}`),
		say(`{"accept": true, "feedback": ""}`))

	team := modelteam.Team{
		Lead:    modelteam.Lead{Adapter: lead, Model: "big"},
		Workers: []modelteam.Worker{{Adapter: worker, Model: "small", Attempts: 2}},
	}
	o, err := team.Run(context.Background(), modelteam.Brief{
		Instructions: "Write a haiku about Go.",
		Criteria:     "Three lines.",
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("by %s:\n%s\n\n", o.By, o.Output)
	fmt.Println(steps(o.Calls))
	// Output:
	// by worker:
	// Gophers write clean code
	// channels carry messages
	// simple and fast builds
	//
	// worker work, attempt 1
	// lead check, attempt 1
	// worker work, attempt 2
	// lead check, attempt 2
}

// A worker that exits non-zero escalates at once, and the lead does the brief itself.
func ExampleTeam_Run_escalation() {
	worker := scripted("worker", failed())
	lead := scripted("lead", say("The lead's haiku"))

	team := modelteam.Team{
		Lead:    modelteam.Lead{Adapter: lead, Model: "big"},
		Workers: []modelteam.Worker{{Adapter: worker, Model: "small"}},
	}
	o, err := team.Run(context.Background(), modelteam.Brief{Instructions: "Write a haiku about Go."})
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("by %s: %s\n", o.By, o.Output)
	fmt.Println("escalated:", o.Escalation().Reason)
	// Output:
	// by lead: The lead's haiku
	// escalated: exit
}

// Do has the lead plan the goal into briefs before the workers do them.
func ExampleTeam_Do() {
	worker := scripted("worker", say("ok"))
	lead := scripted("lead",
		say(`{"briefs": [{"instructions": "Reply with ok.", "criteria": "The reply is ok.", "lead": false}]}`),
		say(`{"accept": true, "feedback": ""}`))

	team := modelteam.Team{
		Lead:    modelteam.Lead{Adapter: lead, Model: "big"},
		Workers: []modelteam.Worker{{Adapter: worker, Model: "small"}},
	}
	w, err := team.Do(context.Background(), modelteam.Brief{Instructions: "Get an ok."})
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("%d brief: %s\n", len(w.Plan.Briefs), w.Plan.Briefs[0].Instructions)
	fmt.Println("output:", string(w.Output))
	// Output:
	// 1 brief: Reply with ok.
	// output: ok
}

// Spend totals only what calls reported, and says how much is missing.
func ExampleOutcome_Spend() {
	worker := scripted("worker", modelcalltest.Response{
		Stdout: []byte("done"),
		Usage:  modelcall.Usage{CostUSD: 0.002, HasCost: true},
	})
	lead := scripted("lead", say(`{"accept": true, "feedback": ""}`)) // reports no usage

	team := modelteam.Team{
		Lead:    modelteam.Lead{Adapter: lead, Model: "big"},
		Workers: []modelteam.Worker{{Adapter: worker, Model: "small"}},
	}
	o, err := team.Run(context.Background(), modelteam.Brief{Instructions: "Do it."})
	if err != nil {
		fmt.Println(err)
		return
	}
	s := o.Spend()
	fmt.Printf("$%.3f reported by %d of %d calls; complete: %t\n", s.CostUSD, s.CostReported, s.Calls, s.CostKnown())
	// Output:
	// $0.002 reported by 1 of 2 calls; complete: false
}
