package secrets

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"mvdan.cc/sh/v3/syntax"
)

// ReviewCommand returns a complete, review-safe rendering of a shell command.
// The boolean is false when the executable or an ambiguous credential-bearing
// argument cannot be interpreted safely enough for a user approval decision.
func ReviewCommand(command string) (string, bool) {
	command = Redact(strings.TrimSpace(command))
	if command == "" {
		return "", true
	}
	powerShellCall := strings.HasPrefix(command, "& ")
	if powerShellCall {
		command = strings.TrimSpace(strings.TrimPrefix(command, "&"))
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return "", false
	}
	complete := true
	syntax.Walk(file, func(node syntax.Node) bool {
		call, ok := node.(*syntax.CallExpr)
		if !ok {
			return true
		}
		for _, assignment := range call.Assigns {
			if assignment.Name != nil && CredentialFieldSensitive(assignment.Name.Value) && assignment.Value != nil {
				redactShellWord(assignment.Value, "[redacted]")
			}
		}
		if !reviewCallArguments(call) {
			complete = false
		}
		return true
	})
	if !complete {
		return "", false
	}
	var output bytes.Buffer
	if err := syntax.NewPrinter().Print(&output, file); err != nil {
		return "", false
	}
	preview := strings.TrimSpace(output.String())
	if powerShellCall {
		preview = "& " + preview
	}
	return preview, true
}

// RedactCommand is retained for diagnostic callers that only need a safe
// string. Approval code must use ReviewCommand and honor its completeness bit.
func RedactCommand(command string) string {
	preview, _ := ReviewCommand(command)
	return preview
}

func reviewCallArguments(call *syntax.CallExpr) bool {
	values := make([]string, len(call.Args))
	for index, argument := range call.Args {
		values[index] = staticShellWord(argument)
	}
	executableIndex, executable, ok := effectiveExecutable(values)
	if !ok {
		return false
	}
	if !reviewNestedCommand(call, values, executableIndex, executable) {
		return false
	}
	dockerLogin := executable == "docker" && dockerSubcommand(values[executableIndex+1:]) == "login"
	curl := executable == "curl"
	for index := executableIndex + 1; index < len(values); index++ {
		argument := values[index]
		if argument == "" {
			continue
		}
		flag, inline, hasInline := strings.Cut(argument, "=")

		if curl && isShortFlag(flag, 'u') {
			if hasInline {
				redactShellWord(call.Args[index], flag+"="+redactUserPassword(inline))
			} else if len(flag) > 2 {
				redactShellWord(call.Args[index], "-u"+redactUserPassword(flag[2:]))
			} else if index+1 < len(values) {
				redactShellWord(call.Args[index+1], redactUserPassword(values[index+1]))
				index++
			} else {
				return false
			}
			continue
		}
		if dockerLogin && isShortFlag(flag, 'p') {
			if hasInline {
				redactShellWord(call.Args[index], flag+"=[redacted]")
			} else if len(flag) > 2 {
				redactShellWord(call.Args[index], "-p[redacted]")
			} else if index+1 < len(values) {
				redactShellWord(call.Args[index+1], "[redacted]")
				index++
			} else {
				return false
			}
			continue
		}
		if dockerLogin && isShortFlag(flag, 'u') {
			if len(flag) == 2 && !hasInline {
				if index+1 >= len(values) {
					return false
				}
				index++
			}
			continue
		}

		sensitivity := credentialFlagSensitivity(flag)
		if sensitivity == flagAmbiguous {
			return false
		}
		if sensitivity == flagSensitive {
			if hasInline {
				redactShellWord(call.Args[index], flag+"=[redacted]")
			} else if index+1 < len(values) {
				redactShellWord(call.Args[index+1], "[redacted]")
				index++
			} else {
				return false
			}
			continue
		}

		if strings.EqualFold(flag, "--user") {
			if hasInline {
				redactShellWord(call.Args[index], flag+"="+redactUserPassword(inline))
			} else if index+1 < len(values) {
				redactShellWord(call.Args[index+1], redactUserPassword(values[index+1]))
				index++
			} else {
				return false
			}
			continue
		}

		if ambiguousShortCredential(flag, hasInline, values, index) {
			return false
		}
	}
	return true
}

func effectiveExecutable(values []string) (int, string, bool) {
	if len(values) == 0 {
		return 0, "", false
	}
	index := 0
	for index < len(values) {
		name := executableName(values[index])
		if name == "" {
			return 0, "", false
		}
		switch name {
		case "sudo":
			index = skipWrapperOptions(values, index+1, sudoOptionsWithValue)
		case "env":
			index = skipEnvPrefix(values, index+1)
		case "command", "nohup":
			index = skipWrapperOptions(values, index+1, nil)
		default:
			return index, name, true
		}
	}
	return 0, "", false
}

var sudoOptionsWithValue = map[string]struct{}{
	"-C": {}, "-D": {}, "-R": {}, "-T": {}, "-g": {}, "-h": {}, "-p": {}, "-r": {}, "-t": {}, "-u": {},
	"--chdir": {}, "--close-from": {}, "--group": {}, "--host": {}, "--prompt": {}, "--role": {}, "--type": {}, "--user": {},
}

func skipWrapperOptions(values []string, index int, withValue map[string]struct{}) int {
	for index < len(values) {
		value := values[index]
		if value == "--" {
			return index + 1
		}
		if !strings.HasPrefix(value, "-") || value == "-" {
			return index
		}
		flag, _, inline := strings.Cut(value, "=")
		if _, ok := withValue[flag]; ok && !inline {
			index += 2
			continue
		}
		index++
	}
	return index
}

func skipEnvPrefix(values []string, index int) int {
	index = skipWrapperOptions(values, index, map[string]struct{}{"-C": {}, "-S": {}, "--chdir": {}, "--split-string": {}})
	for index < len(values) && strings.Contains(values[index], "=") && !strings.HasPrefix(values[index], "=") {
		index++
	}
	return index
}

func executableName(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = strings.ReplaceAll(value, "\\", "/")
	value = filepath.Base(value)
	value = strings.TrimSuffix(strings.ToLower(value), ".exe")
	return value
}

func dockerSubcommand(values []string) string {
	for index := 0; index < len(values); index++ {
		value := values[index]
		if value == "--" {
			if index+1 < len(values) {
				return strings.ToLower(values[index+1])
			}
			return ""
		}
		if !strings.HasPrefix(value, "-") || value == "-" {
			return strings.ToLower(value)
		}
		flag, _, inline := strings.Cut(value, "=")
		if dockerGlobalOptionTakesValue(flag) && !inline {
			index++
		}
	}
	return ""
}

func dockerGlobalOptionTakesValue(flag string) bool {
	switch flag {
	case "--config", "--context", "--host", "--log-level", "-c", "-H", "-l":
		return true
	default:
		return false
	}
}

func reviewNestedCommand(call *syntax.CallExpr, values []string, executableIndex int, executable string) bool {
	commandIndex := -1
	encodedPowerShell := false
	for index := executableIndex + 1; index < len(values); index++ {
		switch executable {
		case "bash", "dash", "sh", "zsh":
			if values[index] == "-c" {
				commandIndex = index + 1
			}
		case "powershell", "pwsh":
			if powerShellCommandOption(values[index]) {
				commandIndex = index + 1
			} else if powerShellEncodedCommandOption(values[index]) {
				commandIndex = index + 1
				encodedPowerShell = true
			}
		case "cmd":
			if strings.EqualFold(values[index], "/c") || strings.EqualFold(values[index], "/k") {
				commandIndex = index + 1
			}
		}
		if commandIndex >= 0 {
			break
		}
	}
	if commandIndex < 0 {
		return true
	}
	if commandIndex >= len(values) || values[commandIndex] == "" {
		return false
	}
	nested := values[commandIndex]
	if encodedPowerShell {
		var ok bool
		nested, ok = decodePowerShellCommand(nested)
		if !ok {
			return false
		}
	}
	preview, ok := ReviewCommand(nested)
	if !ok {
		return false
	}
	redactShellWord(call.Args[commandIndex], preview)
	return true
}

func powerShellCommandOption(value string) bool {
	value = strings.TrimLeft(strings.ToLower(value), "-/")
	return value == "c" || value != "" && (strings.HasPrefix("command", value) || strings.HasPrefix("commandwithargs", value))
}

func powerShellEncodedCommandOption(value string) bool {
	value = strings.TrimLeft(strings.ToLower(value), "-/")
	return value != "" && strings.HasPrefix("encodedcommand", value)
}

func decodePowerShellCommand(value string) (string, bool) {
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(data) == 0 || len(data)%2 != 0 {
		return "", false
	}
	units := make([]uint16, len(data)/2)
	for index := range units {
		units[index] = binary.LittleEndian.Uint16(data[index*2:])
	}
	decoded := strings.TrimSpace(string(utf16.Decode(units)))
	return decoded, decoded != ""
}

type flagSensitivity uint8

const (
	flagSafe flagSensitivity = iota
	flagSensitive
	flagAmbiguous
)

func credentialFlagSensitivity(flag string) flagSensitivity {
	if !strings.HasPrefix(flag, "-") || flag == "-" {
		return flagSafe
	}
	name := strings.TrimLeft(flag, "-")
	if name == "" || len(name) == 1 {
		return flagSafe
	}
	if strings.HasPrefix(flag, "--") {
		if CredentialFieldSensitive(name) {
			return flagSensitive
		}
		return flagSafe
	}
	words := credentialFieldWords(name)
	if len(words) == 0 || !CredentialFieldSensitive(name) {
		return flagSafe
	}
	if credentialWordAtStart(words) {
		return flagSensitive
	}
	return flagAmbiguous
}

func credentialWordAtStart(words []string) bool {
	first := strings.TrimSuffix(words[0], "s")
	switch first {
	case "auth", "authorization", "cookie", "credential", "password", "passwd", "secret", "sig", "signature", "token":
		return true
	case "api", "access", "private":
		return len(words) > 1 && words[1] == "key"
	default:
		return false
	}
}

func isShortFlag(flag string, letter byte) bool {
	return len(flag) >= 2 && flag[0] == '-' && flag[1] == letter && !strings.HasPrefix(flag, "--")
}

func ambiguousShortCredential(flag string, hasInline bool, values []string, index int) bool {
	lower := strings.ToLower(flag)
	if !isShortFlag(lower, 'p') && !isShortFlag(lower, 'u') {
		return false
	}
	return true
}

func staticShellWord(word *syntax.Word) string {
	if word == nil {
		return ""
	}
	if literal := word.Lit(); literal != "" {
		return literal
	}
	if len(word.Parts) == 1 {
		switch part := word.Parts[0].(type) {
		case *syntax.SglQuoted:
			return part.Value
		case *syntax.DblQuoted:
			if len(part.Parts) == 1 {
				if literal, ok := part.Parts[0].(*syntax.Lit); ok {
					return literal.Value
				}
			}
		}
	}
	return ""
}

func redactShellWord(word *syntax.Word, value string) {
	word.Parts = []syntax.WordPart{&syntax.SglQuoted{Value: value}}
}

func redactUserPassword(value string) string {
	if user, _, ok := strings.Cut(value, ":"); ok {
		return user + ":[redacted]"
	}
	return "[redacted]"
}
