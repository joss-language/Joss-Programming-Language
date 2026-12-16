package analyzer

import (
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

// Scalar owners use move checking only. Class owners additionally require a
// deterministic destructor and a destination that takes over cleanup.
func ownsResource(t typesystem.Type) bool {
	return t.Kind == typesystem.Own && t.Element != nil && t.Element.Kind == typesystem.Class
}

func (a *Analyzer) checkDestructor(t typesystem.Type, tok parser.Token) {
	if !ownsResource(t) {
		return
	}
	free, ok := a.lookupMethod(t.Element.Name, "free")
	if !ok || free.Visibility != "public" || free.IsAbstract || free.IsStatic || len(free.Parameters) != 0 || free.ReturnType.Kind != typesystem.Void {
		a.addMemDiag(a.file, tok, "JOSS-MEM-003", "El recurso debe implementar un destructor de instancia público sin parámetros.", "Declara public func free(): void en la clase del recurso.")
	}
}

// Only direct initializers, returns and arguments transfer resources. This
// deliberately excludes conversion to mixed, capture and container insertion.
func (a *Analyzer) acceptOwner(destination typesystem.Type, expr parser.Expression, tok parser.Token) {
	if !ownsResource(destination) {
		return
	}
	switch expr.(type) {
	case *parser.NewExpression, *parser.MoveExpression, *parser.CallExpression:
		a.facts.OwnerDestinations[expr] = destination.Element.Name
	default:
		a.addMemDiag(a.file, tok, "JOSS-MEM-003", "Cada recurso requiere un único propietario inicializado.", "Usa new, move o una función que devuelva own<T>.")
	}
}

func (a *Analyzer) validateOwnerUse(expr parser.Expression, t typesystem.Type) {
	dest, accept := a.facts.OwnerDestinations[expr]
	if !accept && !ownsResource(t) {
		return
	}
	if accept {
		if _, ok := expr.(*parser.NewExpression); ok && t.Kind == typesystem.Class && t.Name == dest {
			return
		}
		if ownsResource(t) && t.Element.Name == dest {
			return
		}
	}
	if _, id := expr.(*parser.Identifier); id && a.movingOwner == expr {
		return
	}
	a.addMemDiag(a.file, tokenOfExpression(expr), "JOSS-MEM-003", "El recurso puede perder su dueño o quedar compartido.", "Transfiere el recurso con move a un destino own<T> del mismo tipo.")
}
