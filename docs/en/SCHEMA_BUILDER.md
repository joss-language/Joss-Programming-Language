# SchemaBuilder

A table defines what data a database stores. Schema creates or modifies that structure; Blueprint describes its columns within a closure. There are adapters for SQLite, MySQL, PostgreSQL and SQL Server, with dialect differences. Schema applies `PREFIX`/`DB_PREFIX` automatically.

[Index](README.md) · Before: [models](MODELOS.md) · After: [migrations](MIGRACIONES.md)

The example requires connection and an owners table that supports the composite key. It is a schematic fragment, not a stand-alone program.

```joss
Schema::create("products", func(Blueprint $table) {
    $table->id()
    $table->string("sku", 50)->unique()
    $table->decimal("price", 10, 2)->default(0)
    $table->unsignedBigInteger("tenant_id")
    $table->unsignedBigInteger("owner_id")
    $table->unique(["tenant_id", "sku"])
    $table->foreign(["tenant_id", "owner_id"])
        ->references(["tenant_id", "id"])
        ->on("owners")
        ->onDelete("cascade")
    $table->timestamps()
})
```

`Schema::hasForeign($table, $constraint)` checks whether a foreign key with that name exists. Use it in migrations that must tolerate partially updated MySQL databases:

```joss
(!Schema::hasForeign("backups", "fk_backups_user")) ? {
    Schema::table("backups", func(mixed $table) {
        $table->foreign("user_id", "fk_backups_user")->references("id")->on("users")->onDelete("cascade")
    })
}
```
<!-- joss-check: requiere una base de datos configurada -->

## Schema

- `create($table, func(Blueprint $blueprint))`
- `table($table, func(Blueprint $blueprint))`
- `rename($from, $to)`
- `drop($table)` and `dropIfExists($table)`
- `hasTable($table)`, `hasColumn($table, $column)` and `hasForeign($table, $constraint)`

## Blueprint

Types: `id`, `increments`, `integer`, `tinyInteger`, `smallInteger`, `mediumInteger`, `bigInteger`, `unsignedInteger`, `unsignedBigInteger`, `float`, `double`, `decimal`, `char`, `string`, `text`, `mediumText`, `longText`, `date`, `dateTime`, `time`, `timestamp`, `timestamps`, `softDeletes`, `boolean`, `json` and `enum`.

Last column modifiers: `nullable`, `unsigned`, `unique()`, `default` and `comment`. `unsigned` and the inline SQL comment are MySQL properties; the other engines preserve the portable type without inventing an equivalent semantics.

Table commands:

- `dropColumn($column)` or `dropColumn([$a, $b])`
- `renameColumn($from, $to)`
- `index($columns, $name=nil)`
- `unique($columns, $name=nil)` or `uniqueIndex(...)`
- `dropIndex($name)`
- `foreign($columns, $name=nil)->references($columns)->on($table)->onDelete($action)->onUpdate($action)`
- `dropForeign($name)`

SQLite rebuilds the table transactionally when a foreign key is added using `Schema::table()`, preserving data, indexes, and explicit triggers. PostgreSQL uses `SERIAL`/`BIGSERIAL`, `JSONB` and equivalent types. SQL Server uses `IDENTITY(1,1) PRIMARY KEY`, `NVARCHAR(MAX)`, `DATETIME2`, and `[...]` delimiters.

On MySQL, `id()` and `increments()` use `AUTO_INCREMENT`. `Schema::table()`
adds foreign keys with `ALTER TABLE` and skips a named constraint if the table
already has it. `default("CURRENT_TIMESTAMP")` uses the database clock on
`timestamp()` and `dateTime()` columns.
