# Databricks driver

## Average results

The SLQ renderer widens directly projected `DECIMAL` averages to `DOUBLE` in SQL so
`unique` compares the values `sq` returns. The `avg` override uses `COALESCE` with a
typed `NULL` to preserve day-time and year-month interval types and values. Inline
arithmetic, proprietary `_avg` calls, and native `sq sql` use Databricks' result types.

## References

- Type precedence, least common types, and implicit casts explain how Databricks types
  projected averages and coerces bound values. See the
  [Databricks SQL data type rules](https://docs.databricks.com/aws/en/sql/language-manual/sql-ref-datatype-rules).
