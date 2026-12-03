package tugql

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Pipes are the extension mechanism of the TugQL text form. The root PIPES
// block declares aliases, and a pipe chain `| alias | alias(name = value).port`
// written after a complete, closed query sends that query's rows through the
// named pipes. A pipe is opaque to DALgo: the caller's TugQLPipeCatalog
// describes it at resolution and the caller's TugQLPipeRunner runs it.
//
// Status: founder-requested MVP awaiting formal approval; see the "Pipes
// extension" section of spec/features/tugql/README.md.

// TugQLPipe declares a pipe alias of a TugQTree, written in the text form as
// one line of the root PIPES block. Name is an unquoted word that is not a
// reserved keyword or an aggregate function name; names are unique
// case-insensitively and distinct from database aliases. Target is an optional
// opaque pipe reference (for example `openflange/r-summary@^0.1`) that must not
// carry a password; when it is empty the caller binds the alias.
type TugQLPipe struct {
	Name   string `json:"name" yaml:"name"`
	Target string `json:"target,omitempty" yaml:"target,omitempty"`
}

// TugQLPipeStage is one stage of a pipe chain: the declared alias in Pipe, the
// named Arguments of its optional call suffix, and the Output port chosen by
// its optional `.port` suffix. An empty Output selects the default output.
type TugQLPipeStage struct {
	Pipe      string              `json:"pipe" yaml:"pipe"`
	Arguments []TugQLPipeArgument `json:"arguments,omitempty" yaml:"arguments,omitempty"`
	Output    string              `json:"output,omitempty" yaml:"output,omitempty"`
}

// TugQLPipeArgument binds one pipe parameter by Name. Expression is either
// `{value: <string, integer or boolean>}` or `{param: <query parameter>}`.
type TugQLPipeArgument struct {
	Name       string         `json:"name" yaml:"name"`
	Expression map[string]any `json:"expression" yaml:"expression"`
}

// tugqlPipe is one declaration of the root PIPES block. It has the shape of a
// database declaration: an alias and an optional opaque target.
type tugqlPipe = tugqlDatabase

type tugqlPipeStage struct {
	Pipe      string              `json:"pipe" yaml:"pipe"`
	Arguments []tugqlPipeArgument `json:"arguments,omitempty" yaml:"arguments,omitempty"`
	Output    string              `json:"output,omitempty" yaml:"output,omitempty"`
}

type tugqlPipeArgument struct {
	Name       string   `json:"name" yaml:"name"`
	Expression exprYAML `json:"expression" yaml:"expression"`
}

const (
	tugqlPipeArgumentShape = "a pipe argument is name = value, where value is a string, integer or boolean literal, or @Parameter"
	tugqlPipeChainPlaces   = "a pipe chain follows the closing parenthesis of a CTE or the last clause of the root query"
)

// validTugQLPipeName reports whether name is an unquoted word that is neither
// a reserved keyword nor an aggregate function, so `| name` and a future
// `name(...)` call are unambiguous.
func validTugQLPipeName(name string) bool {
	return validTugQLDatabaseName(name) && !isTugQLAggregate(name)
}

// validTugQLPipeWord reports whether word can be written unquoted as an
// argument or output port name. Keywords are allowed: the position names it.
func validTugQLPipeWord(word string) bool {
	return validTugQLParamName(word)
}

// tugqlPipeTargetHasPassword reports whether a pipe reference carries a
// password. It is textual, like the database rule, but looks for user
// information only after `://`: a reference such as `std:filter@0.1` or
// `npm:pkg@^1` has `:` before `@` without being a credential.
func tugqlPipeTargetHasPassword(target string) bool {
	for rest := target; ; {
		next := strings.Index(rest, "://")
		if next < 0 {
			break
		}
		rest = rest[next+3:]
		if at := strings.IndexByte(rest, '@'); at >= 0 && !strings.Contains(rest[:at], "/") && strings.Contains(rest[:at], ":") {
			return true
		}
	}
	return tugqlPasswordKey.MatchString(target)
}

// parseTugQLPipe parses one PIPES declaration and returns a diagnostic code
// and message when it is invalid.
func parseTugQLPipe(tokens []tugqlToken) (tugqlPipe, string, string) {
	name := tokens[0]
	if name.Kind != tugqlIdentifier || isQuotedIdentifier(name.Text) || !validTugQLPipeName(name.Text) {
		return tugqlPipe{}, "invalid_pipe", fmt.Sprintf("pipe alias %q must be an unquoted word that is not a reserved keyword or an aggregate function", name.Text)
	}
	pipe := tugqlPipe{Name: name.Text}
	if len(tokens) == 1 {
		return pipe, "", ""
	}
	if len(tokens) != 3 || tokens[1].Text != "=" || tokens[2].Kind != tugqlString || len(tokens[2].Text) == 2 {
		return tugqlPipe{}, "invalid_pipe", "a pipe declaration is alias or alias = '<reference>' with a non-empty single-quoted reference"
	}
	pipe.Target = unquoteString(tokens[2].Text)
	if tugqlPipeTargetHasPassword(pipe.Target) {
		return tugqlPipe{}, "pipe_credentials", "pipe reference must not carry a password: " + pipe.Name
	}
	return pipe, "", ""
}

// isTugQLPipeChainLine reports whether a line is a pipe chain: it starts with
// `|`, or with the `)` that closes a block followed by `|`.
func isTugQLPipeChainLine(tokens []tugqlToken) bool {
	if len(tokens) > 0 && isSymbolToken(tokens[0], "|") {
		return true
	}
	return len(tokens) > 1 && isSymbolToken(tokens[0], ")") && isSymbolToken(tokens[1], "|")
}

// tugqlPipeChainTokens marks every token that sits on a pipe chain line.
// Words there are aliases, argument names and port names, never keywords, so
// keyword-case checks and the formatter leave them alone.
func tugqlPipeChainTokens(tokens []tugqlToken) []bool {
	marks := make([]bool, len(tokens))
	for start := 0; start < len(tokens); {
		end := start + 1
		for end < len(tokens) && tokens[end].Span.Start.Line == tokens[start].Span.Start.Line {
			end++
		}
		if isTugQLPipeChainLine(tokens[start:end]) {
			for i := start; i < end; i++ {
				marks[i] = true
			}
		}
		start = end
	}
	return marks
}

// validateTugQLPipePlacement reports every `|` that cannot start or continue
// a pipe chain: one in the middle of a clause line, and a chain line that is
// followed by more query text. Chains close a query; they never sit inside it.
func validateTugQLPipePlacement(lines []tugqlLine, from int) []tugqlDiagnostic {
	var diags []tugqlDiagnostic
	last := -1
	for i := from; i < len(lines); i++ {
		if len(lines[i].Tokens) != 0 {
			last = i
		}
	}
	for i, line := range lines {
		if isTugQLPipeChainLine(line.Tokens) {
			if i >= from && i != last && isSymbolToken(line.Tokens[0], "|") {
				diags = append(diags, diagnostic("misplaced_pipe", tugqlPipeChainPlaces+", never between clauses", line.Tokens[0].Span))
			}
			continue
		}
		for _, token := range line.Tokens {
			if isSymbolToken(token, "|") {
				diags = append(diags, diagnostic("misplaced_pipe", tugqlPipeChainPlaces+"; '|' is not an operator", token.Span))
			}
		}
	}
	return diags
}

// parseTugQLPipeChain parses the stages of a chain. tokens starts at the
// first `|`; every stage is `| alias`, an optional `(name = value, ...)` call
// suffix and an optional `.port` suffix.
func parseTugQLPipeChain(tokens []tugqlToken) ([]tugqlPipeStage, []tugqlDiagnostic) {
	fail := func(message string, at int) ([]tugqlPipeStage, []tugqlDiagnostic) {
		if at >= len(tokens) {
			at = len(tokens) - 1
		}
		return nil, []tugqlDiagnostic{diagnostic("invalid_pipe_chain", message, tokens[at].Span)}
	}
	var stages []tugqlPipeStage
	for i := 0; i < len(tokens); {
		if !isSymbolToken(tokens[i], "|") {
			return fail("expected '|' before the next pipe stage", i)
		}
		i++
		if i >= len(tokens) || tokens[i].Kind != tugqlIdentifier || isQuotedIdentifier(tokens[i].Text) || !validTugQLPipeName(tokens[i].Text) {
			return fail("'|' must be followed by a pipe alias declared in PIPES", i)
		}
		stage := tugqlPipeStage{Pipe: tokens[i].Text}
		i++
		if i < len(tokens) && isSymbolToken(tokens[i], "(") {
			close := i + 1
			for close < len(tokens) && !isSymbolToken(tokens[close], ")") && !isSymbolToken(tokens[close], "(") {
				close++
			}
			if close >= len(tokens) || isSymbolToken(tokens[close], "(") {
				return fail("pipe arguments must close with ')' and cannot nest parentheses", close)
			}
			arguments, message := parseTugQLPipeArguments(tokens[i+1 : close])
			if message != "" {
				return fail(message, i)
			}
			stage.Arguments = arguments
			i = close + 1
		}
		if i < len(tokens) && isSymbolToken(tokens[i], ".") {
			if i+1 >= len(tokens) || tokens[i+1].Kind != tugqlIdentifier || isQuotedIdentifier(tokens[i+1].Text) || !validTugQLPipeWord(tokens[i+1].Text) {
				return fail("'.' must be followed by an output port name", i)
			}
			stage.Output = tokens[i+1].Text
			i += 2
		}
		stages = append(stages, stage)
	}
	return stages, nil
}

// parseTugQLPipeArguments parses the comma-separated `name = value` list of a
// call suffix and returns a message when it is invalid.
func parseTugQLPipeArguments(tokens []tugqlToken) ([]tugqlPipeArgument, string) {
	if len(tokens) == 0 {
		return nil, ""
	}
	var arguments []tugqlPipeArgument
	seen := map[string]bool{}
	for start := 0; start <= len(tokens); {
		end := start
		for end < len(tokens) && !isSymbolToken(tokens[end], ",") {
			end++
		}
		item := tokens[start:end]
		if len(item) < 3 || item[0].Kind != tugqlIdentifier || isQuotedIdentifier(item[0].Text) || !validTugQLPipeWord(item[0].Text) || !isSymbolToken(item[1], "=") {
			return nil, tugqlPipeArgumentShape
		}
		value, ok := parseTugQLPipeArgumentValue(item[2:])
		if !ok {
			return nil, tugqlPipeArgumentShape
		}
		if seen[item[0].Text] {
			return nil, "pipe argument is given more than once: " + item[0].Text
		}
		seen[item[0].Text] = true
		arguments = append(arguments, tugqlPipeArgument{Name: item[0].Text, Expression: value})
		start = end + 1
	}
	return arguments, ""
}

// parseTugQLPipeArgumentValue parses a string, optionally signed integer or
// boolean literal, or a query parameter.
func parseTugQLPipeArgumentValue(tokens []tugqlToken) (exprYAML, bool) {
	sign := ""
	if len(tokens) == 2 && (isSymbolToken(tokens[0], "-") || isSymbolToken(tokens[0], "+")) && tokens[1].Kind == tugqlNumber {
		sign, tokens = tokens[0].Text, tokens[1:]
	}
	if len(tokens) != 1 {
		return exprYAML{}, false
	}
	token := tokens[0]
	switch {
	case token.Kind == tugqlParameterToken:
		return exprYAML{Param: strings.TrimPrefix(token.Text, "@")}, true
	case token.Kind == tugqlString:
		return exprYAML{Value: valuePtr(unquoteString(token.Text))}, true
	case token.Kind == tugqlNumber:
		number, err := strconv.ParseInt(sign+token.Text, 10, 64)
		if err != nil || number < -(1<<53)+1 || number > (1<<53)-1 {
			return exprYAML{}, false
		}
		return exprYAML{Value: valuePtr(number)}, true
	case isKeyword(token, "true"):
		return exprYAML{Value: valuePtr(true)}, true
	case isKeyword(token, "false"):
		return exprYAML{Value: valuePtr(false)}, true
	}
	return exprYAML{}, false
}

// parseTugQLCloseChain parses the chain written after a CTE's closing
// parenthesis; closer is the whole `) | ...` line.
func parseTugQLCloseChain(closer tugqlLine) ([]tugqlPipeStage, []tugqlDiagnostic) {
	if len(closer.Tokens) == 1 {
		return nil, nil
	}
	return parseTugQLPipeChain(closer.Tokens[1:])
}

// tugqlDefinitionsHavePipeline reports whether any definition, at any CTE
// nesting level, carries a pipe chain.
func tugqlDefinitionsHavePipeline(definitions []tugqlDefinition) bool {
	for _, definition := range definitions {
		if len(definition.Pipeline) != 0 || definition.Query != nil && tugqlDefinitionsHavePipeline(definition.Query.Definitions) {
			return true
		}
	}
	return false
}

// validateTugQLSourcePipes checks a cleanly parsed root document. Every `|`
// token then starts a chain stage, so the token stream locates each use.
func validateTugQLSourcePipes(tree tugqlTree, tokens []tugqlToken) []tugqlDiagnostic {
	declared := map[string]bool{}
	var diags []tugqlDiagnostic
	for _, pipe := range tree.Pipes {
		declared[pipe.Name] = false
		for _, database := range tree.Databases {
			if strings.EqualFold(database.Name, pipe.Name) {
				diags = append(diags, diagnostic("pipe_alias_conflict", "pipe alias is also a database alias: "+pipe.Name, pipe.Span))
			}
		}
	}
	var misused []tugqlDiagnostic
	for i := 0; i+1 < len(tokens); i++ {
		name := tokens[i+1].Text
		if isSymbolToken(tokens[i], "|") {
			if _, ok := declared[name]; !ok {
				misused = append(misused, diagnostic("undeclared_pipe", fmt.Sprintf("pipe chain uses undeclared pipe alias %q", name), tokens[i+1].Span))
				continue
			}
			declared[name] = true
			continue
		}
		if _, ok := declared[tokens[i].Text]; ok && tokens[i].Kind == tugqlIdentifier && isSymbolToken(tokens[i+1], "(") && (i == 0 || !isSymbolToken(tokens[i-1], "|")) {
			declared[tokens[i].Text] = true
			misused = append(misused, diagnostic("pipe_scalar_unsupported", fmt.Sprintf("pipe %q cannot be called as a scalar function in this version; send a query through it with '| %s'", tokens[i].Text, tokens[i].Text), tokens[i].Span))
		}
	}
	for _, pipe := range tree.Pipes {
		if !declared[pipe.Name] {
			diags = append(diags, diagnostic("unused_pipe", "pipe alias is declared but no pipe chain uses it: "+pipe.Name, pipe.Span))
		}
	}
	return append(diags, misused...)
}

// validateTugQLPipeDeclarations checks caller-built declarations with the same
// rules the parser applies to the PIPES block.
func validateTugQLPipeDeclarations(pipes []TugQLPipe, databases []TugQLDatabase) *TugQLDiagnostic {
	seen := map[string]bool{}
	for _, database := range databases {
		seen[strings.ToLower(database.Name)] = true
	}
	for _, pipe := range pipes {
		if !validTugQLPipeName(pipe.Name) {
			return ptrTugQLDiagnostic(formatDiagnostic("invalid_pipe", fmt.Sprintf("pipe alias %q must be an unquoted word that is not a reserved keyword or an aggregate function", pipe.Name)))
		}
		if strings.ContainsAny(pipe.Target, "\r\n") {
			return ptrTugQLDiagnostic(formatDiagnostic("invalid_pipe", "pipe reference must be a single line: "+pipe.Name))
		}
		if tugqlPipeTargetHasPassword(pipe.Target) {
			return ptrTugQLDiagnostic(formatDiagnostic("pipe_credentials", "pipe reference must not carry a password: "+pipe.Name))
		}
		key := strings.ToLower(pipe.Name)
		if seen[key] {
			return ptrTugQLDiagnostic(formatDiagnostic("duplicate_pipe", "pipe alias is declared more than once or is also a database alias: "+pipe.Name))
		}
		seen[key] = true
	}
	return nil
}

// validateTugQLTreePipes checks a caller-built tree: its declarations, and
// that every chain stage names a declared alias and every alias is used.
func validateTugQLTreePipes(public TugQLTree, tree tugqlTree) []TugQLDiagnostic {
	if diagnostic := validateTugQLPipeDeclarations(public.Pipes, public.Databases); diagnostic != nil {
		return []TugQLDiagnostic{*diagnostic}
	}
	declared := map[string]bool{}
	for _, pipe := range tree.Pipes {
		declared[pipe.Name] = false
	}
	undeclared := ""
	var use func(stages []tugqlPipeStage)
	use = func(stages []tugqlPipeStage) {
		for _, stage := range stages {
			if _, ok := declared[stage.Pipe]; ok {
				declared[stage.Pipe] = true
			} else if undeclared == "" {
				undeclared = stage.Pipe
			}
		}
	}
	var walk func(definitions []tugqlDefinition)
	walk = func(definitions []tugqlDefinition) {
		for _, definition := range definitions {
			use(definition.Pipeline)
			if definition.Query != nil {
				walk(definition.Query.Definitions)
			}
		}
	}
	walk(tree.Definitions)
	use(tree.Pipeline)
	if undeclared != "" {
		return []TugQLDiagnostic{formatDiagnostic("undeclared_pipe", fmt.Sprintf("pipe chain uses undeclared pipe alias %q", undeclared))}
	}
	for _, pipe := range tree.Pipes {
		if !declared[pipe.Name] {
			return []TugQLDiagnostic{formatDiagnostic("unused_pipe", "pipe alias is declared but no pipe chain uses it: "+pipe.Name)}
		}
	}
	return nil
}

// validateTugQLPipelineValue checks the stages of a caller-built chain.
func validateTugQLPipelineValue(stages []TugQLPipeStage) error {
	for i, stage := range stages {
		if !validTugQLPipeName(stage.Pipe) {
			return fmt.Errorf("pipeline[%d]: pipe must be a declared pipe alias", i)
		}
		if stage.Output != "" && !validTugQLPipeWord(stage.Output) {
			return fmt.Errorf("pipeline[%d]: output must be a port name", i)
		}
		seen := map[string]bool{}
		for _, argument := range stage.Arguments {
			if !validTugQLPipeWord(argument.Name) || seen[argument.Name] {
				return fmt.Errorf("pipeline[%d]: argument names must be unique words", i)
			}
			seen[argument.Name] = true
			expression, err := importExpression(argument.Expression)
			if err != nil {
				return fmt.Errorf("pipeline[%d]: argument %s: %w", i, argument.Name, err)
			}
			if !validTugQLPipeArgumentExpression(expression) {
				return fmt.Errorf("pipeline[%d]: argument %s must be a string, integer or boolean value, or a parameter", i, argument.Name)
			}
		}
	}
	return nil
}

func validTugQLPipeArgumentExpression(expression exprYAML) bool {
	if expression.Param != "" {
		return true
	}
	if expression.Value == nil {
		return false
	}
	switch (*expression.Value).(type) {
	case string, bool, int, int64:
		return true
	}
	return false
}

// validateTugQLPipelineNode checks the YAML shape of a `pipeline` key. Stage
// values are checked when the tree is imported.
func validateTugQLPipelineNode(node *yaml.Node) error {
	if node == nil {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		return fmt.Errorf("pipeline must be a sequence")
	}
	for i, stage := range node.Content {
		if err := validateTugQLNodeKeys(stage, "pipe stage", map[string]bool{"pipe": true, "arguments": true, "output": true}); err != nil {
			return fmt.Errorf("pipeline[%d]: %w", i, err)
		}
		arguments := tugQLMappingValue(stage, "arguments")
		if arguments == nil {
			continue
		}
		if arguments.Kind != yaml.SequenceNode {
			return fmt.Errorf("pipeline[%d]: arguments must be a sequence", i)
		}
		for _, argument := range arguments.Content {
			if err := validateTugQLNodeKeys(argument, "pipe argument", map[string]bool{"name": true, "expression": true}); err != nil {
				return fmt.Errorf("pipeline[%d]: %w", i, err)
			}
			if err := validateTugQLExpressionNode(tugQLMappingValue(argument, "expression")); err != nil {
				return fmt.Errorf("pipeline[%d]: %w", i, err)
			}
		}
	}
	return nil
}

// validateTugQLPipesNode checks the YAML shape of the `pipes` key.
func validateTugQLPipesNode(node *yaml.Node) error {
	if node == nil {
		return nil
	}
	if node.Kind != yaml.SequenceNode {
		return fmt.Errorf("pipes must be a sequence")
	}
	for i, item := range node.Content {
		if err := validateTugQLNodeKeys(item, "pipe", map[string]bool{"name": true, "target": true}); err != nil {
			return fmt.Errorf("pipes[%d]: %w", i, err)
		}
	}
	return nil
}

func exportTugQLPipeline(stages []tugqlPipeStage) []TugQLPipeStage {
	var out []TugQLPipeStage
	for _, stage := range stages {
		item := TugQLPipeStage{Pipe: stage.Pipe, Output: stage.Output}
		for _, argument := range stage.Arguments {
			item.Arguments = append(item.Arguments, TugQLPipeArgument{Name: argument.Name, Expression: expressionMap(argument.Expression)})
		}
		out = append(out, item)
	}
	return out
}

// importTugQLPipeline converts stages that validateTugQLPipelineValue accepted.
func importTugQLPipeline(stages []TugQLPipeStage) []tugqlPipeStage {
	var out []tugqlPipeStage
	for _, stage := range stages {
		item := tugqlPipeStage{Pipe: stage.Pipe, Output: stage.Output}
		for _, argument := range stage.Arguments {
			expression, _ := importExpression(argument.Expression)
			item.Arguments = append(item.Arguments, tugqlPipeArgument{Name: argument.Name, Expression: expression})
		}
		out = append(out, item)
	}
	return out
}

// printTugQLPipeline renders a chain as `| alias | alias(name = value).port`.
func printTugQLPipeline(stages []tugqlPipeStage) (string, error) {
	parts := make([]string, 0, len(stages))
	for _, stage := range stages {
		text := "| " + stage.Pipe
		if len(stage.Arguments) != 0 {
			arguments := make([]string, 0, len(stage.Arguments))
			for _, argument := range stage.Arguments {
				value, err := printTugQLPipeArgument(argument.Expression)
				if err != nil {
					return "", fmt.Errorf("pipe argument %s: %w", argument.Name, err)
				}
				arguments = append(arguments, argument.Name+" = "+value)
			}
			text += "(" + strings.Join(arguments, ", ") + ")"
		}
		if stage.Output != "" {
			text += "." + stage.Output
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, " "), nil
}

func printTugQLPipeArgument(expression exprYAML) (string, error) {
	if expression.Param != "" {
		return "@" + expression.Param, nil
	}
	// importTugQLTree admitted only a parameter or a string, integer or
	// boolean value here, and integers arrive as int. A negative integer is
	// valid in a chain, unlike in an expression.
	if value, ok := (*expression.Value).(int); ok {
		return strconv.Itoa(value), nil
	}
	return printTugQLValue(*expression.Value)
}
