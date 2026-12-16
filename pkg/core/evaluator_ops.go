package core

import (
	"fmt"
	"reflect"
	"strconv"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
	runtimeframe "github.com/jossecurity/joss/pkg/runtime/frame"
	runtimevalue "github.com/jossecurity/joss/pkg/runtime/value"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func (r *Runtime) evaluateAssign(ae *parser.AssignExpression) interface{} {
	if ident, ok := ae.Left.(*parser.Identifier); ok {
		if slot, resolved := r.slotForIdentifier(ident); resolved {
			if slot.Constant && slot.Initialized {
				panic(&JossError{Type: "ConstantAssignment", Message: fmt.Sprintf("La constante '%s' no puede reasignarse", ident.Value), File: r.CurrentFile, Line: ident.Token.Line})
			}
			if !slot.ByReference {
				if n, ok := r.slotIntegerOperand(ae.Value); ok && (slot.Value.Kind == runtimeframe.Int || slot.Type.Kind == typesystem.Int || (slot.Inferred && !slot.Initialized)) {
					if !slot.Initialized {
						slot.Type = typesystem.Type{Kind: typesystem.Int}
						slot.TypeName = "int"
					}
					slot.SetInt(n)
					return n
				}
				if f, isF, ok := r.slotFloatOperand(ae.Value); ok && isF && (slot.Value.Kind == runtimeframe.Float || slot.Type.Kind == typesystem.Float || (slot.Inferred && !slot.Initialized)) {
					if !slot.Initialized {
						slot.Type = typesystem.Type{Kind: typesystem.Float}
						slot.TypeName = "float"
					}
					slot.SetFloat(f)
					return f
				}
			}
			val := r.evaluateExpression(ae.Value)
			return r.assignSlot(slot, val, false)
		}
		if r.Constants[ident.Value] && r.sourceMapVisible(ident.Value) {
			panic(&JossError{Type: "ConstantAssignment", Message: fmt.Sprintf("La constante '%s' no puede reasignarse", ident.Value), File: r.CurrentFile, Line: ident.Token.Line})
		}
	}
	val := r.evaluateExpression(ae.Value)

	if ident, ok := ae.Left.(*parser.Identifier); ok {
		if assigned, resolved := r.assignLocal(ident, val, false); resolved {
			return assigned
		}
		if reference, exists := r.Variables[ident.Value].(*VariableReference); exists {
			return reference.Set(r, val)
		}
		if expectedType, exists := r.VarTypes[ident.Value]; exists {
			if expectedType != "mixed" {
				val = r.coerceToTypedValue(val, expectedType)
				if !r.checkType(val, expectedType) {
					panic(fmt.Sprintf("Error de Tipado: No se puede asignar valor a '%s' (se espera %s)", ident.Value, expectedType))
				}
			}
		} else if _, alreadyExists := r.Variables[ident.Value]; !alreadyExists || r.Variables[ident.Value] == nil {
			if inferredType := runtimeTypeName(val); inferredType != "" {
				r.VarTypes[ident.Value] = inferredType
			}
		}
		r.Variables[ident.Value] = val
		return val
	}

	if arrLit, ok := ae.Left.(*parser.ArrayLiteral); ok {
		var items []interface{}
		if list, ok := val.([]interface{}); ok {
			items = list
		} else if listMap, ok := val.([]map[string]interface{}); ok {
			for _, item := range listMap {
				items = append(items, item)
			}
		} else {
			items = []interface{}{val}
		}

		for i, elem := range arrLit.Elements {
			var elemVal interface{}
			if i < len(items) {
				elemVal = items[i]
			}
			var ident *parser.Identifier
			if id, ok := elem.(*parser.Identifier); ok {
				ident = id
			} else if assign, ok := elem.(*parser.AssignExpression); ok {
				if id, ok := assign.Left.(*parser.Identifier); ok {
					ident = id
					if elemVal == nil {
						elemVal = r.evaluateExpression(assign.Value)
					}
				}
			}
			if ident != nil {
				r.bindDestructuredVariable(ident, elemVal)
			}
		}
		return val
	}

	if mapLit, ok := ae.Left.(*parser.MapLiteral); ok {
		var m map[string]interface{}
		if valMap, ok := val.(map[string]interface{}); ok {
			m = valMap
		} else {
			m = make(map[string]interface{})
		}

		for keyExpr, valExpr := range mapLit.Pairs {
			keyVal := fmt.Sprint(r.evaluateExpression(keyExpr))
			var extractedVal interface{}
			if item, exists := m[keyVal]; exists {
				extractedVal = item
			}
			var ident *parser.Identifier
			if id, ok := valExpr.(*parser.Identifier); ok {
				ident = id
			} else if assign, ok := valExpr.(*parser.AssignExpression); ok {
				if id, ok := assign.Left.(*parser.Identifier); ok {
					ident = id
					if extractedVal == nil {
						extractedVal = r.evaluateExpression(assign.Value)
					}
				}
			}
			if ident != nil {
				r.bindDestructuredVariable(ident, extractedVal)
			}
		}
		return val
	}

	if member, ok := ae.Left.(*parser.MemberExpression); ok {
		if member.Token.Type == parser.DOUBLE_COLON {
			if className, fieldName, static := r.staticPropertyReference(member); static {
				r.setStaticProperty(className, fieldName, val)
				return val
			}
		}
		left := r.evaluateExpression(member.Left)
		if instance, ok := left.(*Instance); ok {
			return r.setInstanceField(instance, member.Property.Value, val, member.Property.Token.Line)
		}
		fmt.Printf("Error: Asignación a miembro de no-instancia: %v\n", left)
		return nil
	}

	if indexExp, ok := ae.Left.(*parser.IndexExpression); ok {
		if className, fieldName, static := r.staticPropertyReference(indexExp.Left); static {
			index := r.evaluateExpression(indexExp.Index)
			if r.writeStaticMapIndex(className, fieldName, index, val) {
				return val
			}
		}
		if r.currentFrame != nil {
			if idLeft, ok := indexExp.Left.(*parser.Identifier); ok {
				if leftSlot, resolved := r.slotForIdentifier(idLeft); resolved && leftSlot.Initialized {
					if list, ok := leftSlot.Value.Dynamic.([]interface{}); ok {
						if idIdx, ok := indexExp.Index.(*parser.Identifier); ok {
							if idxSlot, idxResolved := r.slotForIdentifier(idIdx); idxResolved && idxSlot.Initialized && idxSlot.Value.Kind == runtimeframe.Int {
								idx := idxSlot.Value.Integer
								if idx >= 0 && idx < int64(len(list)) {
									list[idx] = val
									return val
								}
							}
						}
					}
				}
			}
		}

		left := r.evaluateExpression(indexExp.Left)
		if elementType := r.collectionElementType(indexExp.Left); elementType != nil {
			if _, isInt := val.(int64); !isInt || elementType.Kind != typesystem.Int {
				val = r.coerceToParsedType(val, *elementType)
				if !r.checkParsedType(val, *elementType) {
					panic(&JossError{Type: "TypeError", Message: fmt.Sprintf("El elemento requiere %s", elementType.String()), File: r.CurrentFile, Line: indexExp.Token.Line})
				}
			}
		}

		if indexExp.Index == nil {
			if list, ok := left.([]interface{}); ok {
				newList := append(list, val)
				return r.updateVariable(indexExp.Left, newList)
			}
			fmt.Println("Error: Append [] solo permitido en arrays")
			return nil
		}

		index := r.evaluateExpression(indexExp.Index)

		if m, ok := left.(map[string]interface{}); ok {
			var key string
			if k, ok := index.(string); ok {
				key = k
			} else if n, ok := toInt64Safe(index); ok {
				key = strconv.FormatInt(n, 10)
			}
			if key != "" {
				m[key] = val
				return val
			}
		}

		if list, ok := left.([]interface{}); ok {
			if idx, ok := index.(int64); ok {
				if idx >= 0 && idx < int64(len(list)) {
					list[idx] = val
					return val
				}
			}
		}
	}

	fmt.Printf("Error: Asignación inválida a %T\n", ae.Left)
	return nil
}

func (r *Runtime) collectionElementType(expression parser.Expression) *typesystem.Type {
	if identifier, ok := expression.(*parser.Identifier); ok {
		if slot, resolved := r.slotForIdentifier(identifier); resolved {
			return slot.Type.Element
		}
		if declared, exists := r.VarTypes[identifier.Value]; exists {
			return typesystem.Parse(declared).Element
		}
	} else if member, ok := expression.(*parser.MemberExpression); ok && member.Property != nil {
		left := r.evaluateExpression(member.Left)
		if inst, ok := left.(*Instance); ok {
			if decl := r.lookupInstanceField(inst, member.Property.Value); decl != nil {
				lit := decl.Token.Literal
				if lit == "array" || lit == "[]" {
					return nil
				}
				return typesystem.Parse(lit).Element
			}
		}
	} else if indexExp, ok := expression.(*parser.IndexExpression); ok {
		if parentElem := r.collectionElementType(indexExp.Left); parentElem != nil && parentElem.Element != nil {
			return parentElem.Element
		}
	}
	return nil
}

func (r *Runtime) evaluateArray(al *parser.ArrayLiteral) []interface{} {
	elements := make([]interface{}, 0, len(al.Elements))
	for _, el := range al.Elements {
		if spread, ok := el.(*parser.SpreadExpression); ok {
			val := r.evaluateExpression(spread.Expression)
			if arr, ok := val.([]interface{}); ok {
				elements = append(elements, arr...)
				continue
			}
			rv := reflect.ValueOf(val)
			if rv.IsValid() && rv.Kind() == reflect.Slice {
				for i := 0; i < rv.Len(); i++ {
					elements = append(elements, rv.Index(i).Interface())
				}
				continue
			}
		}
		elements = append(elements, r.evaluateExpression(el))
	}
	return elements
}

func (r *Runtime) evaluateMap(ml *parser.MapLiteral) map[string]interface{} {
	m := make(map[string]interface{}, len(ml.Pairs))
	for k, v := range ml.Pairs {
		if spread, ok := k.(*parser.SpreadExpression); ok {
			val := r.evaluateExpression(spread.Expression)
			if subMap, ok := val.(map[string]interface{}); ok {
				for sk, sv := range subMap {
					m[sk] = sv
				}
				continue
			}
			if subMap, ok := val.(map[interface{}]interface{}); ok {
				for sk, sv := range subMap {
					m[fmt.Sprintf("%v", sk)] = sv
				}
				continue
			}
		}
		key := r.evaluateExpression(k)
		val := r.evaluateExpression(v)
		if keyStr, ok := key.(string); ok {
			m[keyStr] = val
		} else if num, ok := toInt64Safe(key); ok {
			m[strconv.FormatInt(num, 10)] = val
		} else {
			m[fmt.Sprintf("%v", key)] = val
		}
	}
	return m
}

func (r *Runtime) evaluateIndex(ie *parser.IndexExpression) interface{} {
	if className, fieldName, static := r.staticPropertyReference(ie.Left); static {
		index := r.evaluateExpression(ie.Index)
		if value, exists := r.readStaticMapIndex(className, fieldName, index); exists {
			return value
		}
		return nil
	}
	if r.currentFrame != nil {
		if idLeft, ok := ie.Left.(*parser.Identifier); ok {
			if leftSlot, resolved := r.slotForIdentifier(idLeft); resolved && leftSlot.Initialized {
				if list, ok := leftSlot.Value.Dynamic.([]interface{}); ok {
					if idIdx, ok := ie.Index.(*parser.Identifier); ok {
						if idxSlot, idxResolved := r.slotForIdentifier(idIdx); idxResolved && idxSlot.Initialized && idxSlot.Value.Kind == runtimeframe.Int {
							idx := idxSlot.Value.Integer
							if idx >= 0 && idx < int64(len(list)) {
								return list[idx]
							}
						}
					}
				}
			}
		}
	}

	left := r.evaluateExpression(ie.Left)
	index := r.evaluateExpression(ie.Index)
	if view, ok := left.(*Instance); ok && runtimeTypeOf(view).AsSlice().Kind == typesystem.Slice {
		member := &parser.MemberExpression{Property: &parser.Identifier{Token: ie.Token, Value: "get"}}
		if result, found := r.executeResolvedMethod(view, member, []interface{}{index}); found {
			return result
		}
		panic(&JossError{Code: diagnostics.CodeInvalidIndexType, Type: "TypeError", Message: "Missing slice accessor", File: r.CurrentFile, Line: ie.Token.Line})
	}

	if list, ok := left.([]interface{}); ok {
		if idx, ok := index.(int64); ok {
			if idx >= 0 && idx < int64(len(list)) {
				return list[idx]
			}
			panic(&JossError{Code: diagnostics.CodeIndexOutOfRange, Type: "IndexError", Message: fmt.Sprintf("Índice %d fuera de rango para array de longitud %d", idx, len(list)), File: r.CurrentFile, Line: ie.Token.Line, Column: ie.Token.Column})
		} else {
			panic(&JossError{Code: diagnostics.CodeInvalidIndexType, Type: "TypeError", Message: fmt.Sprintf("El índice de array debe ser int, se recibió %T", index), File: r.CurrentFile, Line: ie.Token.Line, Column: ie.Token.Column})
		}
	}

	if m, ok := left.(map[string]interface{}); ok {
		var key string
		if k, ok := index.(string); ok {
			key = k
		} else if n, ok := toInt64Safe(index); ok {
			key = strconv.FormatInt(n, 10)
		} else {
			panic(&JossError{Code: diagnostics.CodeInvalidIndexType, Type: "TypeError", Message: fmt.Sprintf("El índice de map debe ser string o int, se recibió %T", index), File: r.CurrentFile, Line: ie.Token.Line, Column: ie.Token.Column})
		}
		if val, exists := m[key]; exists {
			return val
		}
		return nil
	}

	if str, ok := left.(string); ok {
		if idx, ok := index.(int64); ok {
			if character, exists := runtimevalue.StringIndex(str, idx); exists {
				return character
			}
			panic(&JossError{Code: diagnostics.CodeIndexOutOfRange, Type: "IndexError", Message: fmt.Sprintf("Índice %d fuera de rango para string", idx), File: r.CurrentFile, Line: ie.Token.Line, Column: ie.Token.Column})
		}
		panic(&JossError{Code: diagnostics.CodeInvalidIndexType, Type: "TypeError", Message: fmt.Sprintf("El índice de string debe ser int, se recibió %T", index), File: r.CurrentFile, Line: ie.Token.Line, Column: ie.Token.Column})
	}

	panic(&JossError{Code: diagnostics.CodeInvalidIndexType, Type: "TypeError", Message: fmt.Sprintf("No se puede indexar un valor de tipo %T", left), File: r.CurrentFile, Line: ie.Token.Line, Column: ie.Token.Column})
}

func (r *Runtime) evaluateIsset(ie *parser.IssetExpression) bool {
	for _, arg := range ie.Arguments {
		if !r.checkExistence(arg) {
			return false
		}
	}
	return true
}

func (r *Runtime) evaluateEmpty(ee *parser.EmptyExpression) bool {
	// Only a lookup can be absent. Literals and calls have a value of
	// their own and must participate in the usual truth conversion.
	switch ee.Argument.(type) {
	case *parser.Identifier, *parser.IndexExpression, *parser.MemberExpression:
		if !r.checkExistence(ee.Argument) {
			return true
		}
	}
	return isFalsy(r.evaluateExpression(ee.Argument))
}

func (r *Runtime) updateVariable(exp parser.Expression, newVal interface{}) interface{} {
	if ident, ok := exp.(*parser.Identifier); ok {
		if assigned, resolved := r.assignLocal(ident, newVal, false); resolved {
			return assigned
		}
		r.Variables[ident.Value] = newVal
		return newVal
	}
	if member, ok := exp.(*parser.MemberExpression); ok {
		left := r.evaluateExpression(member.Left)
		if instance, ok := left.(*Instance); ok {
			return r.setInstanceField(instance, member.Property.Value, newVal, member.Property.Token.Line)
		}
	}
	fmt.Println("Error: No se puede actualizar la variable (expresión no soportada)")
	return nil
}

func (r *Runtime) setInstanceField(instance *Instance, name string, value interface{}, line int) interface{} {
	instance.Mu.RLock()
	destroyed := instance.Destroyed
	instance.Mu.RUnlock()
	if destroyed {
		className := "objeto"
		if instance.Class != nil && instance.Class.Name != nil {
			className = instance.Class.Name.Value
		}
		panic(&JossError{
			Type:    "SecurityError",
			Message: fmt.Sprintf("Acceso denegado: el objeto '%s' ya fue destruido por protección", className),
			File:    r.CurrentFile,
			Line:    line,
		})
	}

	if instance.Constants != nil && instance.Constants[name] {
		panic(&JossError{
			Type:    "ConstantAssignment",
			Message: fmt.Sprintf("La propiedad constante '%s' no puede reasignarse", name),
			File:    r.CurrentFile,
			Line:    line,
		})
	}
	if instance.model != nil && !instance.model.query {
		if mutator := r.lookupModelAttributeMethod(instance, "set", name); mutator != nil {
			value = r.CallMethodEvaluated(mutator, instance, []interface{}{value})
		}
	}
	if instance.Class != nil && instance.Class.Name != nil {
		if meta := r.lookupClassMetadata(instance.Class.Name.Value); meta != nil {
			if field, ok := meta.Fields[name]; ok && field.Declaration != nil {
				declaration := field.Declaration
				owner := field.OwnerClass
				if declaration.Visibility != "public" && r.currentClass != owner {
					r.requireMemberAccess(declaration.Visibility, owner, name, line)
				}
				declaredType := declaration.Token.Literal
				if declaredType != "" && declaredType != "var" && declaredType != "mixed" && field.ParsedType.Kind != typesystem.Mixed && field.ParsedType.Kind != typesystem.Unknown {
					if _, isInt := value.(int64); isInt && field.ParsedType.Kind == typesystem.Int {
						// Fast-path: int64 value for int property
					} else if value == nil && field.ParsedType.Kind == typesystem.Union {
						prevClass := r.currentClass
						if owner != "" {
							r.currentClass = owner
						}
						valid := r.checkParsedType(nil, field.ParsedType)
						r.currentClass = prevClass
						if !valid {
							panic(&JossError{
								Type:    "PropertyTypeError",
								Message: fmt.Sprintf("La propiedad '%s' requiere %s", name, declaredType),
								File:    r.CurrentFile,
								Line:    line,
							})
						}
					} else {
						prevClass := r.currentClass
						if owner != "" {
							r.currentClass = owner
						}
						value = r.coerceToParsedType(value, field.ParsedType)
						valid := r.checkParsedType(value, field.ParsedType)
						r.currentClass = prevClass
						if !valid {
							panic(&JossError{
								Type:    "PropertyTypeError",
								Message: fmt.Sprintf("La propiedad '%s' requiere %s", name, declaredType),
								File:    r.CurrentFile,
								Line:    line,
							})
						}
					}
				}
			}
		}
	}
	instance.Mu.Lock()
	instance.Fields[name] = value
	instance.Mu.Unlock()
	return value
}

func (r *Runtime) lookupInstanceField(instance *Instance, name string) *parser.LetStatement {
	declaration, _ := r.lookupInstanceFieldOwner(instance, name)
	return declaration
}

func (r *Runtime) lookupInstanceFieldOwner(instance *Instance, name string) (*parser.LetStatement, string) {
	if instance == nil || instance.Class == nil || instance.Class.Name == nil {
		return nil, ""
	}
	meta := r.lookupClassMetadata(instance.Class.Name.Value)
	if meta != nil {
		if field, ok := meta.Fields[name]; ok {
			return field.Declaration, field.OwnerClass
		}
	}
	return nil, ""
}

func (r *Runtime) bindDestructuredVariable(ident *parser.Identifier, val interface{}) {
	if assigned, resolved := r.assignLocal(ident, val, false); resolved {
		_ = assigned
		return
	}
	if reference, exists := r.Variables[ident.Value].(*VariableReference); exists {
		reference.Set(r, val)
		return
	}
	if expectedType, exists := r.VarTypes[ident.Value]; exists {
		if expectedType != "mixed" {
			val = r.coerceToTypedValue(val, expectedType)
			if !r.checkType(val, expectedType) {
				panic(fmt.Sprintf("Error de Tipado: No se puede asignar valor a '%s' (se espera %s)", ident.Value, expectedType))
			}
		}
	} else if _, alreadyExists := r.Variables[ident.Value]; !alreadyExists || r.Variables[ident.Value] == nil {
		if inferredType := runtimeTypeName(val); inferredType != "" {
			r.VarTypes[ident.Value] = inferredType
		}
	}
	r.Variables[ident.Value] = val
}
