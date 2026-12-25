#!/bin/bash
set -e

# Script to apply test_data.sql to PostgreSQL database
echo "Applying test_data.sql to PostgreSQL database..."

# Default database connection parameters
DB_HOST="localhost"
DB_PORT="5432"
DB_NAME="postgres"
DB_USER="postgres"  # Default PostgreSQL user

# Parse command line arguments
while [[ $# -gt 0 ]]; do
    case $1 in
        --host=*)
            DB_HOST="${1#*=}"
            shift
            ;;
        --port=*)
            DB_PORT="${1#*=}"
            shift
            ;;
        --dbname=*)
            DB_NAME="${1#*=}"
            shift
            ;;
        --user=*)
            DB_USER="${1#*=}"
            shift
            ;;
        --file=*)
            CUSTOM_SQL_FILE="${1#*=}"
            shift
            ;;
        --help)
            echo "Usage: $0 [options]"
            echo "Options:"
            echo "  --host=HOSTNAME      Database server host (default: localhost)"
            echo "  --port=PORT          Database server port (default: 5432)"
            echo "  --dbname=DBNAME      Database name (default: dbngn)"
            echo "  --user=USERNAME      Database user (default: postgres)"
            echo "  --file=FILENAME      Path to SQL file (default: test_data.sql in script directory)"
            echo "  --help               Show this help message"
            exit 0
            ;;
        *)
            echo "Unknown option: $1"
            echo "Use --help for usage information"
            exit 1
            ;;
    esac
done

# Path to the SQL file
if [ -z "$CUSTOM_SQL_FILE" ]; then
    SQL_FILE="$(dirname "$0")/test_data.sql"
else
    SQL_FILE="$CUSTOM_SQL_FILE"
fi

# Check if the SQL file exists
if [ ! -f "$SQL_FILE" ]; then
    echo "Error: SQL file not found at $SQL_FILE"
    exit 1
fi

# Check if psql is installed
if ! command -v psql &> /dev/null; then
    echo "Error: psql command not found. Please install PostgreSQL client tools."
    exit 1
fi

# Display connection information
echo "Database connection parameters:"
echo "  Host:     $DB_HOST"
echo "  Port:     $DB_PORT"
echo "  Database: $DB_NAME"
echo "  User:     $DB_USER"
echo "  SQL File: $SQL_FILE"
echo ""

# Apply the SQL file to the database
echo "Executing SQL file: $SQL_FILE"
echo "This may take some time depending on the size of the SQL file..."

# Execute the SQL file
if psql -h "$DB_HOST" -p "$DB_PORT" -d "$DB_NAME" -U "$DB_USER" -f "$SQL_FILE"; then
    echo "SQL file applied successfully!"
else
    echo "Error: Failed to apply SQL file"
    exit 1
fi
