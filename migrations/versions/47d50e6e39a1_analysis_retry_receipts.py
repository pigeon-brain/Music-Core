"""Durable receipts for explicit engine analysis retries."""

import sqlalchemy as sa
from alembic import op

revision = "47d50e6e39a1"
down_revision = "a1c94db273e8"
branch_labels = None
depends_on = None


def upgrade():
    op.create_table(
        "analysis_retry_receipts",
        sa.Column("command_id", sa.String(36), nullable=False),
        sa.Column("owner_id", sa.String(100), nullable=False),
        sa.Column("provider_key", sa.String(64), nullable=False),
        sa.Column("failure_version", sa.String(64), nullable=False),
        sa.Column("state", sa.String(16), nullable=False),
        sa.Column("reason", sa.String(32)),
        sa.Column("task_id", sa.String(36)),
        sa.Column("created_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("checked_at", sa.DateTime(timezone=True)),
        sa.PrimaryKeyConstraint("command_id"),
    )
    op.create_index(
        "ix_analysis_retry_failure_fence", "analysis_retry_receipts",
        ["provider_key", "failure_version"], unique=True,
        postgresql_where=sa.text("state <> 'rejected'"),
        sqlite_where=sa.text("state <> 'rejected'"),
    )
    op.create_index(
        "ix_analysis_retry_owner_provider_latest", "analysis_retry_receipts",
        ["owner_id", "provider_key", "created_at", "command_id"],
    )


def downgrade():
    op.drop_table("analysis_retry_receipts")
