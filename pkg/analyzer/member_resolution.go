package analyzer

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func (a *Analyzer) inferNew(expression *parser.NewExpression, current *scope) typesystem.Type {
	inferArguments := func() {
		for _, argument := range expression.Arguments {
			a.inferExpression(argument, current)
		}
	}
	if expression.Class == nil {
		inferArguments()
		return typesystem.Type{Kind: typesystem.Unknown}
	}
	className := expression.Class.Value
	class, exists := a.classes[className]
	if !exists {
		inferArguments()
		a.add("JOSS-SYM-004", diagnostics.SeverityError, a.file, expression.Class.Token,
			fmt.Sprintf("Class `%s` does not exist.", className),
			"The class was not found in project sources, native classes or loaded plugin symbols.", "Check the class name and plugin configuration.")
		return typesystem.Type{Kind: typesystem.Unknown}
	}
	if class.Visibility == "private" && class.File != "" && class.File != a.file {
		a.add("JOSS-ACCESS-001", diagnostics.SeverityError, a.file, expression.Class.Token,
			fmt.Sprintf("Class `%s` is private to `%s`.", className, class.File),
			"Private project declarations are visible only in their source file.", "Use a public class or instantiate it from its declaring file.")
	}
	if class.IsAbstract {
		inferArguments()
		a.add("JOSS-DECL-006", diagnostics.SeverityError, a.file, expression.Class.Token,
			fmt.Sprintf("Cannot instantiate abstract class `%s`.", className),
			"Abstract classes cannot be directly instantiated.", "Instantiate a concrete subclass that implements all abstract methods.")
		return typesystem.Type{Kind: typesystem.Unknown}
	}
	constructor, ok := class.Methods["Init"]
	if !ok {
		constructor, ok = class.Methods["constructor"]
	}
	if ok {
		constructor = instantiateGenericCallable(constructor, class, expression.TypeArguments)
		a.checkCall(constructor, expression.Arguments, current, expression.Class.Token)
	} else {
		inferArguments()
	}
	instanceName := className
	if len(expression.TypeArguments) > 0 {
		args := make([]string, 0, len(expression.TypeArguments))
		for _, argument := range expression.TypeArguments {
			args = append(args, argument.Literal)
		}
		instanceName += "<" + strings.Join(args, ", ") + ">"
	}
	return typesystem.Type{Kind: typesystem.Class, Name: instanceName}
}

func instantiateGenericCallable(callable Callable, class Class, arguments []parser.Token) Callable {
	if len(class.TypeParameters) == 0 || len(arguments) != len(class.TypeParameters) {
		return callable
	}
	bindings := make(map[string]typesystem.Type, len(arguments))
	for i, parameter := range class.TypeParameters {
		bindings[parameter] = typesystem.Parse(arguments[i].Literal)
	}
	// A Callable copy still shares the declaration's parameter slice.
	callable.Parameters = append([]Parameter(nil), callable.Parameters...)
	for i := range callable.Parameters {
		callable.Parameters[i].Type = callable.Parameters[i].Type.Substitute(bindings)
	}
	callable.ReturnType = callable.ReturnType.Substitute(bindings)
	return callable
}

func (a *Analyzer) inferMember(expression *parser.MemberExpression, current *scope) typesystem.Type {
	if expression == nil {
		return typesystem.Type{Kind: typesystem.Unknown}
	}
	receiver, nullable := a.resolvedMemberReceiver(expression, current)
	if receiver.Kind == typesystem.Class && expression.Property != nil {
		if enumDef, isEnum := a.enums[receiver.Name]; isEnum {
			if caseType, ok := enumDef.Cases[expression.Property.Value]; ok {
				return caseType
			}
		}
		if field, exists := a.lookupField(receiver.Name, expression.Property.Value); exists {
			if !a.canAccess(field.Visibility, field.Owner) {
				a.accessError(expression.Property.Token, field.Visibility, field.Owner, expression.Property.Value)
			}
			if nullable && expression.NullSafe {
				return nullableType(field.Type)
			}
			return field.Type
		}
	}
	return typesystem.Type{Kind: typesystem.Unknown}
}

func (a *Analyzer) resolvedMemberReceiver(expression *parser.MemberExpression, current *scope) (typesystem.Type, bool) {
	receiver := a.memberReceiverType(expression, current)
	if cls := receiver.SliceClass(); cls != "" {
		receiver = typesystem.Type{Kind: typesystem.Class, Name: cls}
	}
	if ownsResource(receiver) {
		if expression.Property != nil && expression.Property.Value == "free" {
			a.addMemDiag(a.file, expression.Property.Token, "JOSS-MEM-002", "El propietario ya libera el recurso al salir de su ámbito.", "Elimina la llamada manual a free.")
		}
		receiver = *receiver.Element
	}
	if receiver.Kind != typesystem.Union || !hasTypeKind(receiver, typesystem.Null) {
		return receiver, false
	}
	nonNull := receiver.Without(typesystem.Null)
	if !expression.NullSafe {
		a.add("JOSS-FLOW-003", diagnostics.SeverityWarning, a.file, expression.Token,
			fmt.Sprintf("Member access may dereference nullable value `%s`.", receiver.String()),
			"The value can be null on a path that reaches this access.",
			"Check the value against null first or use the null-safe `?->` operator.")
	}
	return nonNull, true
}

func hasTypeKind(valueType typesystem.Type, kind typesystem.Kind) bool {
	for _, member := range valueType.Members() {
		if member.Kind == kind {
			return true
		}
	}
	return false
}

func nullableType(valueType typesystem.Type) typesystem.Type {
	if valueType.Kind == typesystem.Null || hasTypeKind(valueType, typesystem.Null) {
		return valueType
	}
	return typesystem.Parse(valueType.String() + "|null")
}

// memberReceiverType preserves lexical shadowing for instance access while
// giving the explicit static operator its source-level meaning. Core exposes
// native class singletons as globals, so resolving those globals first would
// otherwise erase the class metadata used for arity and member diagnostics.
func (a *Analyzer) memberReceiverType(expression *parser.MemberExpression, current *scope) typesystem.Type {
	if expression != nil && expression.Token.Type == parser.DOUBLE_COLON {
		if identifier, ok := expression.Left.(*parser.Identifier); ok {
			if _, exists := a.classes[identifier.Value]; exists {
				return typesystem.Type{Kind: typesystem.Class, Name: identifier.Value}
			}
			if _, exists := a.interfaces[identifier.Value]; exists {
				return typesystem.Type{Kind: typesystem.Class, Name: identifier.Value}
			}
			if _, exists := a.enums[identifier.Value]; exists {
				return typesystem.Type{Kind: typesystem.Class, Name: identifier.Value}
			}
		}
	}
	return a.receiverType(expression.Left, current)
}

func (a *Analyzer) canAccess(visibility, owner string) bool {
	if visibility == "" || visibility == "public" || owner == "" {
		return true
	}
	if a.currentClass == owner {
		return true
	}
	if visibility == "private" || a.currentClass == "" {
		return false
	}
	for className := a.currentClass; className != ""; {
		class, exists := a.classes[className]
		if !exists || class.SuperClass == "" {
			return false
		}
		if class.SuperClass == owner {
			return true
		}
		className = class.SuperClass
	}
	return false
}

func (a *Analyzer) accessError(token parser.Token, visibility, owner, member string) {
	a.add("JOSS-ACCESS-002", diagnostics.SeverityError, a.file, token,
		fmt.Sprintf("Member `%s::%s` is `%s` and is not accessible here.", owner, member, visibility),
		"Private members are limited to their class; protected members also allow subclasses.", "Expose a public method or move the access into an allowed class.")
}

func (a *Analyzer) receiverType(expression parser.Expression, current *scope) typesystem.Type {
	if identifier, ok := expression.(*parser.Identifier); ok {
		// A local may intentionally have the same spelling as its class (a common
		// model pattern). Lexical symbols shadow class names for instance access.
		if value, exists := current.resolve(identifier.Value); exists {
			value.Used = true
			return value.Type
		}
		if _, exists := a.classes[identifier.Value]; exists {
			return typesystem.Type{Kind: typesystem.Class, Name: identifier.Value}
		}
		if _, exists := a.interfaces[identifier.Value]; exists {
			return typesystem.Type{Kind: typesystem.Class, Name: identifier.Value}
		}
		if _, exists := a.enums[identifier.Value]; exists {
			return typesystem.Type{Kind: typesystem.Class, Name: identifier.Value}
		}
	}
	return a.inferExpression(expression, current)
}

func (a *Analyzer) lookupMethod(className, methodName string) (Callable, bool) {
	className = genericBaseName(className)
	if iface, ok := a.interfaces[className]; ok {
		return a.lookupInterfaceMethod(iface, methodName, map[string]bool{})
	}
	visited := map[string]bool{}
	for className != "" && !visited[className] {
		visited[className] = true
		class, exists := a.classes[className]
		if !exists {
			return Callable{}, false
		}
		if method, exists := class.Methods[methodName]; exists {
			return method, true
		}
		className = class.SuperClass
	}
	return Callable{}, false
}

func (a *Analyzer) lookupInterfaceMethod(iface Interface, methodName string, visited map[string]bool) (Callable, bool) {
	if visited[iface.Name] {
		return Callable{}, false
	}
	visited[iface.Name] = true
	if method, exists := iface.Methods[methodName]; exists {
		return method, true
	}
	for _, extName := range iface.Extends {
		if parentIface, exists := a.interfaces[extName]; exists {
			if m, ok := a.lookupInterfaceMethod(parentIface, methodName, visited); ok {
				return m, true
			}
		}
	}
	return Callable{}, false
}

func (a *Analyzer) lookupField(className, fieldName string) (Field, bool) {
	className = genericBaseName(className)
	visited := map[string]bool{}
	for className != "" && !visited[className] {
		visited[className] = true
		class, exists := a.classes[className]
		if !exists {
			return Field{}, false
		}
		if field, exists := class.Fields[fieldName]; exists {
			return field, true
		}
		className = class.SuperClass
	}
	return Field{}, false
}

func genericBaseName(name string) string {
	if index := strings.IndexByte(name, '<'); index >= 0 {
		return strings.TrimSpace(name[:index])
	}
	return name
}
