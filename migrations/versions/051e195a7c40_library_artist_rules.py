"""Store library artist rules separately from disposable scan reports."""

from alembic import op
import sqlalchemy as sa

from core.models import DialectJSON

revision = "051e195a7c40"
down_revision = "c81925a30f62"
branch_labels = None
depends_on = None


def upgrade():
    op.create_table(
        "library_artist_rules",
        sa.Column("library_id", sa.String(36), sa.ForeignKey("libraries.id", ondelete="CASCADE"), primary_key=True),
        sa.Column("literal_names", DialectJSON(), nullable=False),
        sa.Column("version", sa.Integer(), nullable=False),
        sa.CheckConstraint("version > 0", name="ck_library_artist_rules_version"),
    )


def downgrade():
    op.drop_table("library_artist_rules")
