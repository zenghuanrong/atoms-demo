package main

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

type plan struct{ Title string }
type result struct{ HTML string }

func init() {
	schema.RegisterName[*plan]("einotest_plan_v1")
	schema.RegisterName[*result]("einotest_result_v1")
}

type memStore struct{ m map[string][]byte }

func (s *memStore) Get(ctx context.Context, id string) ([]byte, bool, error) {
	v, ok := s.m[id]
	return v, ok, nil
}
func (s *memStore) Set(ctx context.Context, id string, v []byte) error {
	s.m[id] = v
	return nil
}

func main() {
	ctx := context.Background()
	g := compose.NewGraph[string, *result]()
	_ = g.AddLambdaNode("plan", compose.InvokableLambda(func(ctx context.Context, in string) (*plan, error) {
		fmt.Println("plan node ran")
		return &plan{Title: "demo:" + in}, nil
	}))
	_ = g.AddLambdaNode("generate", compose.InvokableLambda(func(ctx context.Context, in *plan) (*result, error) {
		fmt.Println("generate node ran:", in.Title)
		return &result{HTML: "<html>" + in.Title + "</html>"}, nil
	}))
	_ = g.AddEdge(compose.START, "plan")
	_ = g.AddEdge("plan", "generate")
	_ = g.AddEdge("generate", compose.END)

	r, err := g.Compile(ctx, compose.WithCheckPointStore(&memStore{m: map[string][]byte{}}), compose.WithInterruptBeforeNodes([]string{"generate"}))
	if err != nil {
		panic(err)
	}
	_, err = r.Invoke(ctx, "hello", compose.WithCheckPointID("run1"))
	info, ok := compose.ExtractInterruptInfo(err)
	fmt.Printf("interrupt=%v info=%+v err=%v\n", ok, info, err)
	if !ok {
		panic("no interrupt")
	}
	rCtx := compose.Resume(ctx)
	out, err := r.Invoke(rCtx, "hello", compose.WithCheckPointID("run1"))
	fmt.Printf("resume out=%+v err=%v\n", out, err)
}
