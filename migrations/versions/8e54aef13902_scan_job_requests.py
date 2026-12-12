"""Persist submitted scan scope and manual retry lineage."""

from alembic import op
import sqlalchemy as sa

revision = "8e54aef13902"
down_revision = "051e195a7c40"
branch_labels = None
depends_on = None


def upgrade():
    op.create_table(
        "scan_job_requests",
        sa.Column("job_id", sa.String(36), sa.ForeignKey("scan_jobs.id", ondelete="CASCADE"), primary_key=True),
        sa.Column("operation", sa.JSON(), nullable=False),
        sa.Column("source_fingerprint", sa.String(64), nullable=False),
        sa.Column("retry_of", sa.String(36), sa.ForeignKey("scan_jobs.id"), unique=True),
    )


def downgrade():
    op.drop_table("scan_job_requests")
