package recipe

import (
	"context"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/recipe"
)

// ValidName はレシピ名として使えるか(英小文字で始まる英小文字・数字・- の 32 字以内。: は使えない)。
func ValidName(n string) bool { return recipe.NameRE.MatchString(n) }

// ParseError はレシピの本文の誤り(行ごとに改行で区切る。無ければ空)。
func ParseError(body string) string {
	_, why := recipe.Parse(body)
	return why
}

// Part は部品の 1 つ。Ops・Args は空白区切り。
type Part struct {
	Name      string   `api:"name" json:"name"`
	Side      string   `api:"side" json:"side"`
	Risk      string   `api:"risk" json:"risk"`
	HumanOnly bool     `api:"human_only" json:"human_only"`
	Runner    string   `api:"runner" json:"runner"`
	Ops       []string `api:"ops" json:"ops"`
	Args      []string `api:"args" json:"args"`
	Desc      string   `api:"desc" json:"desc"`
}

// PartsReq は recipe.part.list の入力。
type PartsReq struct{}

// PartsResult は部品の表。
type PartsResult struct {
	Parts []Part `api:"parts" json:"parts"`
}

// PartCheckReq は recipe.part.check の入力。Args は <名前>=<値> の並び。
type PartCheckReq struct {
	Part string   `api:"part"`
	Args []string `api:"args,optional"`
}

// PartCheckResult は部品と引数で決まる判定の操作。Failed は判定の操作を作れなかった理由(Part は入っている。tb は見出しを出してから 1 で終わる)。
type PartCheckResult struct {
	Part      Part     `api:"part" json:"part"`
	CheckedOp []string `api:"checked_ops" json:"checked_ops"`
	Failed    string   `api:"failed,optional" json:"failed,omitempty"`
}

// PartRiskReq は recipe.part.risk の入力(, 区切りの部品の並び。部品の名前に , は無い)。
type PartRiskReq struct {
	Parts string `api:"parts"`
}

// PartRiskResult は部品の並びのリスク階層(最大)。
type PartRiskResult struct {
	Risk string `api:"risk" json:"risk"`
}

func fields(s string) []string {
	if f := strings.Fields(s); f != nil {
		return f
	}
	return []string{}
}

func part(p recipe.Part) Part {
	return Part{Name: p.Name, Side: p.Side, Risk: p.Risk, HumanOnly: p.HumanOnly(), Runner: p.Runner, Ops: fields(p.Ops), Args: fields(p.Args), Desc: p.Desc}
}

func notPart(name string) error {
	return define.Errorf(define.CodeNotFound, "部品の一覧にありません: %s(tb parts)", name)
}

// partOps は部品の表を読む操作(DB は使わない)。
func partOps(env *app.Env) []app.Op {
	return []app.Op{
		app.Query(env, "recipe.part.list", app.Entry("cmd:recipe:parts", "tb parts"),
			func(context.Context, PartsReq) (PartsResult, error) {
				r := PartsResult{Parts: []Part{}}
				for _, p := range recipe.Parts() {
					r.Parts = append(r.Parts, part(p))
				}
				return r, nil
			},
			define.Doc("レシピの部品の表(名前・副作用・リスク階層・実行役・判定の操作・引数)"),
			define.Authz("cmd:recipe:parts"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/recipe-parts"),
		),
		app.Command(env, "recipe.part.check", app.Entry("cmd:recipe:part-check", "tb part-check"),
			func(_ context.Context, in PartCheckReq) (PartCheckResult, error) {
				p, ok := recipe.Lookup(in.Part)
				if !ok {
					return PartCheckResult{}, notPart(in.Part)
				}
				val, why := recipe.CheckArgs(p, in.Args)
				if why != "" {
					return PartCheckResult{}, define.Errorf(define.CodeInvalidArgument, "part-check: %s", why)
				}
				ops, err := recipe.Ops(p, val)
				if err != nil {
					return PartCheckResult{Part: part(p), CheckedOp: []string{}, Failed: err.Error()}, nil
				}
				if ops == nil {
					ops = []string{}
				}
				return PartCheckResult{Part: part(p), CheckedOp: ops}, nil
			},
			define.Doc("部品と引数を確かめ、判定に使う操作を返す(何も書かない。引数が配列なので POST)"),
			define.Authz("cmd:recipe:part-check"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("POST /v1/recipe-parts/check"),
		),
		app.Query(env, "recipe.part.risk", app.Entry("cmd:recipe:part-risk", "tb part-risk"),
			func(_ context.Context, in PartRiskReq) (PartRiskResult, error) {
				names := strings.Split(in.Parts, ",")
				for _, a := range names {
					if a == "" {
						return PartRiskResult{}, define.Errorf(define.CodeInvalidArgument, "part-risk <部品>,...(空の部品があります)")
					}
					if _, ok := recipe.Lookup(a); !ok {
						return PartRiskResult{}, notPart(a)
					}
				}
				return PartRiskResult{Risk: recipe.RiskMax(names)}, nil
			},
			define.Doc("部品の並びのリスク階層(最大)"),
			define.Authz("cmd:recipe:part-risk"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/recipe-parts/risk"),
		),
	}
}
