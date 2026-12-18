package analyzer

import (
	"strings"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
)

// Follow local copies of length-delimited data. Do not classify arbitrary
// strings, C terminators, or user methods by their spelling alone.
type binaryKind uint8

const (
	binaryUnknown binaryKind = iota
	binaryPayload
	binaryOctet
)

func (a *Analyzer) binaryKindOf(expr parser.Expression, current *scope) binaryKind {
	switch n := expr.(type) {
	case *parser.Identifier:
		if v, ok := current.resolve(cleanName(n.Value)); ok {
			return v.binary
		}
	case *parser.CallExpression:
		if a.facts == nil {
			return binaryUnknown
		}
		f := a.facts.ResolvedCalls[n]
		switch f.TargetID {
		case "builtin::base64_decode", "builtin::urldecode", "builtin::rawurldecode", "builtin::file_get_contents":
			return binaryPayload
		case "builtin::strval":
			if len(n.Arguments) == 1 && a.binaryKindOf(n.Arguments[0], current) == binaryPayload {
				return binaryPayload
			}
		case "builtin::__joss_string_byte_at", "builtin::ord":
			if len(n.Arguments) > 0 && a.binaryKindOf(n.Arguments[0], current) == binaryPayload {
				return binaryOctet
			}
		}
		if f.Kind == CallKindNativeStatic || f.Kind == CallKindMethod && strings.HasPrefix(f.TargetID, "method:<std/") {
			i := strings.LastIndex(f.TargetID, "::")
			if i < 0 {
				return binaryUnknown
			}
			target := f.TargetID[i+2:]
			member, ok := n.Function.(*parser.MemberExpression)
			if !ok {
				return binaryUnknown
			}
			switch a.facts.InferredTypes[member.Left].Name + "::" + target {
			case "ByteBuffer::toString", "JossBuffer::toString", "FileStream::read", "StreamReader::readToEnd", "Socket::receive":
				return binaryPayload
			case "ByteBuffer::get", "JossBuffer::get", "JossBytes::readU8", "JossByteView::get":
				return binaryOctet
			}
		}
	}
	return binaryUnknown
}

func (a *Analyzer) checkByteTerminator(condition parser.Expression, current *scope) {
	cmp, ok := condition.(*parser.InfixExpression)
	if !ok {
		return
	}
	value, zero := cmp.Left, cmp.Right
	if _, ok := value.(*parser.IntegerLiteral); ok {
		value, zero = zero, value
		if cmp.Operator != "!=" && cmp.Operator != "!==" && cmp.Operator != "<" {
			return
		}
	} else if cmp.Operator != "!=" && cmp.Operator != "!==" && cmp.Operator != ">" {
		return
	}
	lit, ok := zero.(*parser.IntegerLiteral)
	if !ok || lit.Value != 0 || a.binaryKindOf(value, current) != binaryOctet {
		return
	}
	a.add(diagnostics.CodeBinaryTerminator, diagnostics.SeverityError, a.file, cmp.Token,
		"El bucle usa un byte cero como fin de datos binarios.",
		"El primer cero puede cortar el recorrido aunque queden bytes por leer.",
		"Compara el índice con el tamaño en bytes o recorre una vista con longitud explícita.")
}

func (a *Analyzer) checkByteConversion(call *parser.CallExpression, current *scope) {
	if len(call.Arguments) != 1 {
		return
	}
	switch a.facts.ResolvedCalls[call].TargetID {
	case "builtin::__joss_byte_string", "builtin::chr":
		if a.binaryKindOf(call.Arguments[0], current) != binaryOctet {
			return
		}
		a.add(diagnostics.CodeBinaryConversion, diagnostics.SeverityError, a.file, tokenOfExpression(call.Function),
			"Esta conversión puede descartar un byte cero.",
			"La cadena de un solo byte termina en cero y no conserva ese valor como dato.",
			"Usa appendByte en un buffer y obtiene el resultado con toString().")
	}
}
