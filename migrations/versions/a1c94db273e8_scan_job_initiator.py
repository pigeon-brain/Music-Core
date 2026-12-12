"""Preserve which full scan requests explicitly reset the automatic failure budget."""

from alembic import op
import sqlalchemy as sa

revision = "a1c94db273e8"
down_revision = "8e54aef13902"
branch_labels = None
depends_on = None


def upgrade():
    op.add_column("scan_job_requests", sa.Column("initiator", sa.String(12), nullable=True))


def downgrade():
    op.drop_column("scan_job_requests", "initiator")
